package model

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
)

// Admission covers both durable append and publication in the balance snapshot.
// Rotation takes the write lock after all shared reservations have committed.
var batchAdmission sync.RWMutex

// Concurrent callers share a sync without a timer or an unbounded worker queue.
// The persisted IDs are also used for the SQL receipts and shutdown snapshots.
type quotaWriteGroup struct {
	once sync.Once
	data bytes.Buffer
	err  error
}

var quotaJournal = struct {
	groupMu    sync.Mutex
	pending    *quotaWriteGroup
	writer     sync.Mutex
	file       *os.File
	generation string
	activePath atomic.Pointer[string]
	failed     atomic.Bool
}{generation: common.GetUUID()}

func quotaJournalID(generation, kind string, id int) string {
	return fmt.Sprintf("%s-%s-%d", generation, kind, id)
}

func appendQuotaJournal(kind, id, delta int) error {
	return appendQuotaJournalEntry(kind, id, delta, "")
}

func appendQuotaJournalEntry(kind, id, delta int, sharedID string) error {
	item := batchFlushItem{TargetId: id, Kind: batchItemKindUser}
	switch kind {
	case BatchUpdateTypeUserQuota:
		item.QuotaDelta = delta
	case BatchUpdateTypeTokenQuota:
		item.Kind = batchItemKindToken
		item.QuotaDelta = delta
	case BatchUpdateTypeChannelUsedQuota:
		item.Kind = batchItemKindChannel
		item.QuotaDelta = delta
	case BatchUpdateTypeUsedQuota:
		item.UsedDelta = delta
	case BatchUpdateTypeRequestCount:
		item.RequestDelta = delta
	default:
		return errors.New("unknown batch quota kind")
	}
	item.SharedQuota = common.RedisEnabled && (kind == BatchUpdateTypeUserQuota || kind == BatchUpdateTypeTokenQuota)
	// A shared journal entry is a reference. The SQL transaction determines
	// the amount, including whether this write ever committed at all.
	if item.SharedQuota {
		item.QuotaDelta = 0
	}
	item.BatchId = quotaJournalID(quotaJournal.generation, item.Kind, id)
	if sharedID != "" {
		item.BatchId = sharedID
	}
	if err := validateBatchFlushItem(item); err != nil {
		return err
	}
	data, err := common.Marshal(item)
	if err != nil {
		return err
	}

	quotaJournal.groupMu.Lock()
	if quotaJournal.pending == nil {
		quotaJournal.pending = &quotaWriteGroup{}
	}
	group := quotaJournal.pending
	fmt.Fprintf(&group.data, "%08x ", crc32.ChecksumIEEE(data))
	group.data.Write(data)
	group.data.WriteByte('\n')
	quotaJournal.groupMu.Unlock()

	group.once.Do(func() {
		quotaJournal.writer.Lock()
		defer quotaJournal.writer.Unlock()
		quotaJournal.groupMu.Lock()
		quotaJournal.pending = nil
		quotaJournal.groupMu.Unlock()
		group.err = syncQuotaJournal(group.data.Bytes())
		quotaJournal.failed.Store(group.err != nil)
		if group.err != nil {
			batchLastErrVal.Store("quota journal write failed")
			common.SysError("failed to persist quota changes: " + group.err.Error())
		}
	})
	return group.err
}

func syncQuotaJournal(data []byte) error {
	if quotaJournal.file == nil {
		path := getBatchJournalPath() + ".wal." + quotaJournal.generation
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		quotaJournal.activePath.Store(&path)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		quotaJournal.file = f
	}
	f := quotaJournal.file
	start, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if err != nil {
		// A rejected append must not be replayed after a caller retries.
		if truncErr := f.Truncate(start); truncErr != nil {
			markCorruptJournalPath(f.Name())
			return errors.Join(err, truncErr)
		}
		return errors.Join(err, f.Sync())
	}
	return nil
}

// The caller holds batchAdmission exclusively. Files become eligible for
// cleanup only after the corresponding SQL receipts have been verified.
func sealQuotaJournal() string {
	generation := quotaJournal.generation
	if f := quotaJournal.file; f != nil {
		if err := f.Close(); err != nil {
			quotaJournal.failed.Store(true)
			common.SysError("close quota journal: " + err.Error())
		}
		quotaJournal.file = nil
		batchJournalPersisted.Store(true)
	}
	quotaJournal.activePath.Store(nil)
	quotaJournal.generation = common.GetUUID()
	return generation
}

func readQuotaJournal(path string) ([]batchFlushItem, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	reader := bufio.NewReader(file)
	var items []batchFlushItem
	indexes := map[string]int{}
	var tailErr error
	for {
		line, err := reader.ReadSlice('\n')
		if err == io.EOF {
			if len(line) > 0 {
				tailErr = fmt.Errorf("incomplete final quota journal entry in %s", path)
			}
			break
		}
		if err != nil {
			return nil, err
		}
		line = bytes.TrimSuffix(line, []byte{'\n'})
		if len(line) < 10 || string(line[:9]) != fmt.Sprintf("%08x ", crc32.ChecksumIEEE(line[9:])) {
			return nil, fmt.Errorf("quota journal checksum mismatch in %s", path)
		}
		var entry batchFlushItem
		if err := common.Unmarshal(line[9:], &entry); err != nil {
			return nil, err
		}
		if err := validateBatchFlushItem(entry); err != nil {
			return nil, err
		}
		if entry.SharedQuota && (entry.QuotaDelta != 0 || entry.Kind == batchItemKindChannel) {
			return nil, fmt.Errorf("invalid shared quota reference in %s", path)
		}
		i, exists := indexes[entry.BatchId]
		if !exists {
			indexes[entry.BatchId] = len(items)
			items = append(items, entry)
			continue
		}
		aggregate := &items[i]
		if entry.TargetId != aggregate.TargetId || entry.Kind != aggregate.Kind {
			return nil, fmt.Errorf("conflicting quota journal target in %s", path)
		}
		aggregate.SharedQuota = aggregate.SharedQuota || entry.SharedQuota
		aggregate.QuotaDelta += entry.QuotaDelta
		aggregate.UsedDelta += entry.UsedDelta
		aggregate.RequestDelta += entry.RequestDelta
	}
	if err := reconcileJournalHolds(items); err != nil {
		return nil, err
	}
	nonzero := items[:0]
	for _, item := range items {
		if item.QuotaDelta != 0 || item.UsedDelta != 0 || item.RequestDelta != 0 {
			nonzero = append(nonzero, item)
		}
	}
	return nonzero, tailErr
}

func isQuotaJournal(path string) bool {
	return strings.HasPrefix(path, getBatchJournalPath()+".wal.")
}
