package model

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var tokenSortColumns = map[string]string{
	"id":            "id",
	"name":          "name",
	"status":        "status",
	"quota":         "remain_quota",
	"group":         "group",
	"created_time":  "created_time",
	"accessed_time": "accessed_time",
	"expired_time":  "expired_time",
}

type TokenSortOptions struct {
	SortBy    string
	SortOrder string
}

func NewTokenSortOptions(sortBy string, sortOrder string) TokenSortOptions {
	normalizedSortBy := strings.ToLower(strings.TrimSpace(sortBy))
	normalizedSortOrder := strings.ToLower(strings.TrimSpace(sortOrder))
	if _, ok := tokenSortColumns[normalizedSortBy]; !ok {
		normalizedSortBy = "id"
		normalizedSortOrder = "desc"
	} else if normalizedSortOrder != "asc" {
		normalizedSortOrder = "desc"
	}

	return TokenSortOptions{
		SortBy:    normalizedSortBy,
		SortOrder: normalizedSortOrder,
	}
}

func (options TokenSortOptions) Apply(query *gorm.DB) *gorm.DB {
	columnName, ok := tokenSortColumns[options.SortBy]
	if !ok {
		columnName = tokenSortColumns["id"]
	}

	orderedQuery := query.Order(clause.OrderByColumn{
		Column: clause.Column{Name: columnName},
		Desc:   options.SortOrder != "asc",
	})
	if columnName != tokenSortColumns["id"] {
		orderedQuery = orderedQuery.Order(clause.OrderByColumn{
			Column: clause.Column{Name: "id"},
			Desc:   true,
		})
	}
	return orderedQuery
}

func resolveTokenSortOptions(sortOptions []TokenSortOptions) TokenSortOptions {
	if len(sortOptions) == 0 {
		return NewTokenSortOptions("", "")
	}
	return sortOptions[0]
}

type Token struct {
	Id                 int            `json:"id"`
	UserId             int            `json:"user_id" gorm:"index"`
	Key                string         `json:"key" gorm:"type:varchar(128);uniqueIndex"`
	Status             int            `json:"status" gorm:"default:1"`
	Name               string         `json:"name" gorm:"index" `
	CreatedTime        int64          `json:"created_time" gorm:"bigint"`
	AccessedTime       int64          `json:"accessed_time" gorm:"bigint"`
	ExpiredTime        int64          `json:"expired_time" gorm:"bigint;default:-1"` // -1 means never expired
	BatchReserved      int64          `json:"-" gorm:"not null;default:0;->"`
	RemainQuota        int            `json:"remain_quota" gorm:"default:0"`
	UnlimitedQuota     bool           `json:"unlimited_quota"`
	ModelLimitsEnabled bool           `json:"model_limits_enabled"`
	ModelLimits        string         `json:"model_limits" gorm:"type:text"`
	AllowIps           *string        `json:"allow_ips" gorm:"default:''"`
	UsedQuota          int            `json:"used_quota" gorm:"default:0"` // used quota
	Group              string         `json:"group" gorm:"default:''"`
	CrossGroupRetry    bool           `json:"cross_group_retry"` // 跨分组重试，仅auto分组有效
	DeletedAt          gorm.DeletedAt `gorm:"index"`
}

func (token *Token) Clean() {
	token.Key = ""
}

func MaskTokenKey(key string) string {
	if key == "" {
		return ""
	}
	if len(key) <= 4 {
		return strings.Repeat("*", len(key))
	}
	if len(key) <= 8 {
		return key[:2] + "****" + key[len(key)-2:]
	}
	return key[:4] + "**********" + key[len(key)-4:]
}

func (token *Token) GetFullKey() string {
	return token.Key
}

func (token *Token) GetMaskedKey() string {
	return MaskTokenKey(token.Key)
}

func (token *Token) GetIpLimits() []string {
	// delete empty spaces
	//split with \n
	ipLimits := make([]string, 0)
	if token.AllowIps == nil {
		return ipLimits
	}
	cleanIps := strings.ReplaceAll(*token.AllowIps, " ", "")
	if cleanIps == "" {
		return ipLimits
	}
	ips := strings.Split(cleanIps, "\n")
	for _, ip := range ips {
		ip = strings.TrimSpace(ip)
		ip = strings.ReplaceAll(ip, ",", "")
		if ip != "" {
			ipLimits = append(ipLimits, ip)
		}
	}
	return ipLimits
}

func GetAllUserTokens(userId int, startIdx int, num int, sortOptions ...TokenSortOptions) ([]*Token, error) {
	var tokens []*Token
	var err error
	order := resolveTokenSortOptions(sortOptions)
	readSeq := batchCommitSeq.Load()
	err = order.Apply(DB.Where("user_id = ?", userId)).Limit(num).Offset(startIdx).Find(&tokens).Error
	if err == nil {
		err = applyAvailableTokenBalances(tokens, readSeq)
	}
	return tokens, err
}

// sanitizeLikePattern 校验并清洗用户输入的 LIKE 搜索模式。
// 规则：
//  1. 转义 ! 和 _（使用 ! 作为 ESCAPE 字符，兼容 MySQL/PostgreSQL/SQLite）
//  2. 连续的 % 合并为单个 %
//  3. 最多允许 2 个 %
//  4. 含 % 时（模糊搜索），去掉 % 后关键词长度必须 >= 2
//  5. 不含 % 时按精确匹配
func sanitizeLikePattern(input string) (string, error) {
	// 1. 先转义 ESCAPE 字符 ! 自身，再转义 _
	//    使用 ! 而非 \ 作为 ESCAPE 字符，避免 MySQL 中反斜杠的字符串转义问题
	input = strings.ReplaceAll(input, "!", "!!")
	input = strings.ReplaceAll(input, `_`, `!_`)

	if err := validateLikePattern(input); err != nil {
		return "", err
	}

	// 5. 无 % 时，精确全匹配
	return input, nil
}

func validateLikePattern(input string) error {
	// 1. 连续的 % 直接拒绝
	if strings.Contains(input, "%%") {
		return errors.New("搜索模式中不允许包含连续的 % 通配符")
	}

	// 2. 统计 % 数量，不得超过 2
	count := strings.Count(input, "%")
	if count > 2 {
		return errors.New("搜索模式中最多允许包含 2 个 % 通配符")
	}

	// 3. 含 % 时，去掉 % 后关键词长度必须 >= 2
	if count > 0 {
		stripped := strings.ReplaceAll(input, "%", "")
		if len(stripped) < 2 {
			return errors.New("使用模糊搜索时，关键词长度至少为 2 个字符")
		}
	}

	return nil
}

const searchHardLimit = 100

func SearchUserTokens(userId int, keyword string, token string, offset int, limit int, sortOptions ...TokenSortOptions) (tokens []*Token, total int64, err error) {
	// model 层强制截断
	if limit <= 0 || limit > searchHardLimit {
		limit = searchHardLimit
	}
	if offset < 0 {
		offset = 0
	}

	if token != "" {
		token = strings.TrimPrefix(token, "sk-")
	}

	// 超量用户（令牌数超过上限）只允许精确搜索，禁止模糊搜索
	maxTokens := operation_setting.GetMaxUserTokens()
	hasFuzzy := strings.Contains(keyword, "%") || strings.Contains(token, "%")
	if hasFuzzy {
		count, err := CountUserTokens(userId)
		if err != nil {
			common.SysLog("failed to count user tokens: " + err.Error())
			return nil, 0, errors.New("获取令牌数量失败")
		}
		if int(count) > maxTokens {
			return nil, 0, errors.New("令牌数量超过上限，仅允许精确搜索，请勿使用 % 通配符")
		}
	}

	baseQuery := DB.Model(&Token{}).Where("user_id = ?", userId)

	// 非空才加 LIKE 条件，空则跳过（不过滤该字段）
	if keyword != "" {
		keywordPattern, err := sanitizeLikePattern(keyword)
		if err != nil {
			return nil, 0, err
		}
		baseQuery = baseQuery.Where("name LIKE ? ESCAPE '!'", keywordPattern)
	}
	if token != "" {
		tokenPattern, err := sanitizeLikePattern(token)
		if err != nil {
			return nil, 0, err
		}
		baseQuery = baseQuery.Where(commonKeyCol+" LIKE ? ESCAPE '!'", tokenPattern)
	}

	// 先查匹配总数（用于分页，受 maxTokens 上限保护，避免全表 COUNT）
	err = baseQuery.Limit(maxTokens).Count(&total).Error
	if err != nil {
		common.SysError("failed to count search tokens: " + err.Error())
		return nil, 0, errors.New("搜索令牌失败")
	}

	// 再分页查数据
	order := resolveTokenSortOptions(sortOptions)
	readSeq := batchCommitSeq.Load()
	err = order.Apply(baseQuery).Offset(offset).Limit(limit).Find(&tokens).Error
	if err != nil {
		common.SysError("failed to search tokens: " + err.Error())
		return nil, 0, errors.New("搜索令牌失败")
	}
	if err := applyAvailableTokenBalances(tokens, readSeq); err != nil {
		return nil, 0, err
	}
	return tokens, total, nil
}

func applyAvailableTokenBalances(tokens []*Token, readSeq uint64) error {
	for _, token := range tokens {
		delta := -int(token.BatchReserved)
		if common.BatchUpdateEnabled && !common.RedisEnabled {
			queued, active := snapshotPendingAndInFlight(BatchUpdateTypeTokenQuota, token.Id)
			if len(active) != 0 || readSeq != batchCommitSeq.Load() {
				fresh, _, _, err := readConsistentTokenSnapshot(token.Id)
				if err != nil {
					return err
				}
				token.RemainQuota, token.UsedQuota = fresh.RemainQuota, fresh.UsedQuota
				continue
			}
			delta += queued
		}
		token.RemainQuota += delta
		token.UsedQuota -= delta
	}
	return nil
}

// A cached exhausted token may have been credited, disabled or removed since
// the snapshot. Only the current row and its spendable balance can enable it.
func recoverExhaustedToken(id int, key string) (*Token, error) {
	var current Token
	err := runLockedTokenTransaction(id, func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).Where("id = ?", id).First(&current).Error; err != nil {
			return err
		}
		if current.Key != key {
			return gorm.ErrRecordNotFound
		}
		available, err := settlementAvailableQuota(tx, BatchUpdateTypeTokenQuota, id, current.RemainQuota, current.BatchReserved)
		if err != nil {
			return err
		}
		current.UsedQuota += current.RemainQuota - int(available)
		current.RemainQuota = int(available)
		if current.Status != common.TokenStatusExhausted || (!current.UnlimitedQuota && available <= 0) ||
			(current.ExpiredTime != -1 && current.ExpiredTime < common.GetTimestamp()) {
			return nil
		}
		res := tx.Model(&Token{}).Where("id = ? AND status = ?", id, common.TokenStatusExhausted).
			UpdateColumn("status", common.TokenStatusEnabled)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		current.Status = common.TokenStatusEnabled
		return nil
	})
	if common.RedisEnabled {
		if delErr := invalidateTokenCache(id, key); delErr != nil {
			markTokenRedisDirty(id)
		}
	}
	return &current, err
}

func ValidateUserToken(key string) (token *Token, err error) {
	if key == "" {
		return nil, ErrTokenNotProvided
	}
	token, err = GetTokenByKey(key, false)
	if err == nil && token.Status == common.TokenStatusExhausted && (token.UnlimitedQuota || token.RemainQuota > 0) {
		token, err = recoverExhaustedToken(token.Id, normalizeRawTokenKey(key))
	}
	if err == nil {
		if token.Status != common.TokenStatusEnabled {
			return token, ErrTokenInvalid
		}
		if token.ExpiredTime != -1 && token.ExpiredTime < common.GetTimestamp() {
			if !common.RedisEnabled {
				token.Status = common.TokenStatusExpired
				err := DB.Model(&Token{}).Where("id = ? AND status = ? AND expired_time = ?", token.Id, common.TokenStatusEnabled, token.ExpiredTime).
					UpdateColumn("status", token.Status).Error
				if err != nil {
					common.SysLog("failed to update token status" + err.Error())
				}
			}
			return token, ErrTokenInvalid
		}
		if !token.UnlimitedQuota && token.RemainQuota <= 0 {
			// Do not persist TokenStatusExhausted while batch updates are active or un-flushed,
			// because temporary in-memory pre-consume holds may be refunded shortly after.
			if !common.RedisEnabled && !shouldUseBatchQueue() && getPendingBatchDelta(BatchUpdateTypeTokenQuota, token.Id) == 0 {
				token.Status = common.TokenStatusExhausted
				err := DB.Model(&Token{}).Where("id = ? AND status = ? AND unlimited_quota = ? AND remain_quota - batch_reserved <= 0",
					token.Id, common.TokenStatusEnabled, false).UpdateColumn("status", token.Status).Error
				if err != nil {
					common.SysLog("failed to update token status" + err.Error())
				}
			}
			return token, ErrTokenInvalid
		}
		return token, nil
	}
	common.SysLog("ValidateUserToken: failed to get token: " + err.Error())
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrTokenInvalid
	}
	return nil, fmt.Errorf("%w: %v", ErrDatabase, err)
}

func GetTokenByIds(id int, userId int) (*Token, error) {
	if id == 0 || userId == 0 {
		return nil, errors.New("id 或 userId 为空！")
	}
	token, _, _, err := readConsistentTokenSnapshot(id)
	if err != nil {
		return nil, err
	}
	if token.UserId != userId {
		return nil, gorm.ErrRecordNotFound
	}
	return &token, nil
}

var ErrInsufficientTokenQuota = errors.New("insufficient token quota")

func applyPendingTokenQuotaDelta(token *Token) {
	if token == nil {
		return
	}
	pending := getPendingBatchDelta(BatchUpdateTypeTokenQuota, token.Id)
	token.RemainQuota += pending
	token.UsedQuota -= pending
}

func GetTokenById(id int) (*Token, error) {
	if id == 0 {
		return nil, errors.New("id 为空！")
	}
	if common.RedisEnabled && !isTokenRedisDirty(id) {
		// Resolve the cache identity first, then acquire the ticket before
		// reading the balance and status used to populate it.
		var identity Token
		if err := DB.Select(commonKeyCol).First(&identity, id).Error; err != nil {
			return nil, err
		}
		return readTokenForCache(id, identity.Key)
	}
	token, _, _, err := readConsistentTokenSnapshot(id)
	return &token, err
}

func GetTokenByKey(key string, fromDB bool) (token *Token, err error) {
	key = normalizeRawTokenKey(key)
	if !fromDB {
		if isInvalidTokenNegativeCached(key) {
			return nil, gorm.ErrRecordNotFound
		}
		if common.RedisEnabled && ensureRedisCacheTrusted() {
			// Try Redis first
			cachedToken, cacheErr := cacheGetTokenByKey(key)
			if cacheErr == nil {
				if !isTokenRedisDirty(cachedToken.Id) {
					return cachedToken, nil
				}
				if delErr := invalidateTokenCache(cachedToken.Id, key); delErr == nil {
					clearTokenRedisDirty(cachedToken.Id)
				}
			}
			// Don't return error - fall through to DB
		}
	}
	token, err = readConsistentTokenByKeySnapshot(key)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			recordInvalidTokenNegativeCache(key)
		}
		return nil, err
	}
	return token, nil
}

func (token *Token) Insert() error {
	var err error
	err = DB.Create(token).Error
	if err == nil {
		clearInvalidTokenNegativeCache(token.Key)
	}
	return err
}

// Update saves token settings without replacing the accounting columns.
func (token *Token) Update() error {
	return token.updateSettings(nil, true)
}

// UpdateWithQuota applies an explicit limit edit only to the balance the caller read.
func (token *Token) UpdateWithQuota(newRemain *int) error {
	return token.updateSettings(newRemain, false)
}

func (token *Token) updateSettings(newRemain *int, updateStatus bool) error {
	adjust := newRemain != nil
	if common.BatchUpdateEnabled {
		queued, inFlight := snapshotPendingAndInFlight(BatchUpdateTypeTokenQuota, token.Id)
		if adjust || token.BatchReserved != 0 || queued != 0 || len(inFlight) != 0 {
			FlushBatchUpdate()
		}
	}
	if adjust {
		mu := lockQuotaShard(token.Id)
		defer mu.Unlock()
		queued, inFlight := snapshotPendingAndInFlight(BatchUpdateTypeTokenQuota, token.Id)
		if queued != 0 || len(inFlight) != 0 || getTokenInFlightRedisHold(token.Id) != 0 {
			return ErrTokenQuotaChanged
		}
	}

	updates := map[string]any{
		"name": token.Name, "expired_time": token.ExpiredTime,
		"unlimited_quota": token.UnlimitedQuota, "model_limits_enabled": token.ModelLimitsEnabled,
		"model_limits": token.ModelLimits, "allow_ips": token.AllowIps, "group": token.Group,
		"cross_group_retry": token.CrossGroupRetry,
	}
	if updateStatus && token.Status != common.TokenStatusExhausted {
		updates["status"] = token.Status
	} else if token.ExpiredTime == -1 || token.ExpiredTime >= common.GetTimestamp() {
		if token.UnlimitedQuota || (adjust && *newRemain > 0) {
			updates["status"] = gorm.Expr("CASE WHEN status = ? THEN ? ELSE status END", common.TokenStatusExhausted, common.TokenStatusEnabled)
		} else if !adjust {
			updates["status"] = gorm.Expr("CASE WHEN status = ? AND remain_quota - batch_reserved > 0 THEN ? ELSE status END",
				common.TokenStatusExhausted, common.TokenStatusEnabled)
		}
	}
	_, err := runWithDirectTokenMutationSeq(token.Id, func() error {
		q := DB.Model(&Token{}).Where("id = ?", token.Id)
		if adjust {
			// A peer posting an existing hold changes the raw columns but
			// leaves both spendable and used balances unchanged.
			q = q.Where("remain_quota - batch_reserved = ? AND used_quota + batch_reserved = ?", token.RemainQuota, token.UsedQuota)
			updates["remain_quota"] = gorm.Expr("batch_reserved + ?", *newRemain)
		}
		res := q.Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if adjust && res.RowsAffected == 0 {
			return ErrTokenQuotaChanged
		}
		return nil
	})
	token.invalidateAfterWrite()
	if err != nil {
		return err
	}
	fresh, _, _, err := readConsistentTokenSnapshot(token.Id)
	if err != nil {
		return err
	}
	*token = fresh
	return nil
}

var ErrTokenQuotaChanged = errors.New("token quota changed")

func (token *Token) SelectUpdate() (err error) {
	// This can update zero values
	_, err = runWithDirectTokenMutationSeq(token.Id, func() error {
		return DB.Model(token).Select("accessed_time", "status").Updates(token).Error
	})
	token.invalidateAfterWrite()
	return err
}

// Invalidate even on an ambiguous commit. A rollback just costs a cache miss.
func (token *Token) invalidateAfterWrite() {
	if !common.RedisEnabled {
		clearInvalidTokenNegativeCache(token.Key)
		return
	}
	rawKey := token.Key
	if rawKey == "" && token.Id > 0 {
		_ = DB.Unscoped().Model(&Token{}).Select(commonKeyCol).Where("id = ?", token.Id).Scan(&rawKey).Error
	}
	if rawKey == "" {
		markTokenRedisDirty(token.Id)
		return
	}
	if err := invalidateTokenCache(token.Id, rawKey); err != nil {
		markTokenRedisDirty(token.Id)
		common.SysLog("failed to invalidate token cache: " + err.Error())
	} else {
		clearTokenRedisDirty(token.Id)
	}
}

func (token *Token) Delete() error {
	err := DB.Delete(token).Error
	token.invalidateAfterWrite()
	return err
}

func (token *Token) IsModelLimitsEnabled() bool {
	return token.ModelLimitsEnabled
}

func (token *Token) GetModelLimits() []string {
	if token.ModelLimits == "" {
		return []string{}
	}
	return strings.Split(token.ModelLimits, ",")
}

func (token *Token) GetModelLimitsMap() map[string]bool {
	limits := token.GetModelLimits()
	limitsMap := make(map[string]bool)
	for _, limit := range limits {
		limitsMap[limit] = true
	}
	return limitsMap
}

func DisableModelLimits(tokenId int) error {
	token, err := GetTokenById(tokenId)
	if err != nil {
		return err
	}
	token.ModelLimitsEnabled = false
	token.ModelLimits = ""
	return token.UpdateWithQuota(nil)
}

func DeleteTokenById(id int, userId int) (err error) {
	// Why we need userId here? In case user want to delete other's token.
	if id == 0 || userId == 0 {
		return errors.New("id 或 userId 为空！")
	}
	token := Token{Id: id, UserId: userId}
	err = DB.Where(token).First(&token).Error
	if err != nil {
		return err
	}
	return token.Delete()
}

func IncreaseTokenQuota(tokenId int, key string, quota int) (err error) {
	if quota < 0 {
		return errors.New("quota 不能为负数！")
	}
	if ok, opSeq, batchErr := tryAddBatchRecordWithSeq(BatchUpdateTypeTokenQuota, tokenId, quota); batchErr != nil {
		return batchErr
	} else if ok {
		if common.RedisEnabled {
			if cacheErr := cacheIncrTokenQuotaAtSeq(tokenId, key, int64(quota), opSeq); cacheErr != nil {
				markTokenRedisDirty(tokenId)
				common.SysLog("failed to increase token quota: " + cacheErr.Error())
			}
		}
		return nil
	}
	opSeq, err := runWithDirectTokenMutationSeq(tokenId, func() error {
		return increaseTokenQuota(tokenId, quota)
	})
	if err != nil {
		if common.RedisEnabled {
			if delErr := invalidateTokenCache(tokenId, key); delErr != nil {
				markTokenRedisDirty(tokenId)
			}
		}
		return err
	}
	if common.RedisEnabled {
		if cacheErr := cacheIncrTokenQuotaAtSeq(tokenId, key, int64(quota), opSeq); cacheErr != nil {
			markTokenRedisDirty(tokenId)
			common.SysLog("failed to increase token quota: " + cacheErr.Error())
		}
	}
	return nil
}

func increaseTokenQuota(id int, quota int) (err error) {
	return increaseTokenQuotaWithDB(DB, id, quota)
}

func increaseTokenQuotaWithDB(db *gorm.DB, id int, quota int) (err error) {
	res := db.Unscoped().Model(&Token{}).Where("id = ?", id).Updates(
		map[string]interface{}{
			"remain_quota":  gorm.Expr("remain_quota + ?", quota),
			"used_quota":    gorm.Expr("used_quota - ?", quota),
			"accessed_time": common.GetTimestamp(),
		},
	)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		// A batch receipt is committed only after the callback has verified
		// a physical deletion. Direct callers still require a real row.
		if _, batched := res.Get(batchSettingKeyID); batched {
			return nil
		}
		return errBatchTargetNotFound
	}
	if quota > 0 {
		// Re-enable tokens that were only auto-marked Exhausted once a refund restores positive quota
		// (never touches manually Disabled, Expired, or soft-deleted tokens).
		err := db.Session(&gorm.Session{NewDB: true}).Model(&Token{}).
			Where("id = ? AND status = ? AND remain_quota - batch_reserved > 0 AND (expired_time = -1 OR expired_time >= ?)",
				id, common.TokenStatusExhausted, common.GetTimestamp()).
			UpdateColumn("status", common.TokenStatusEnabled).Error
		if err != nil {
			// The credit already posted. Validation retries only the status change.
			common.SysError("failed to restore credited token status: " + err.Error())
		}
	}
	return nil
}

func DecreaseTokenQuota(id int, key string, quota int) (err error) {
	if quota < 0 {
		return errors.New("quota 不能为负数！")
	}
	if !common.RedisEnabled && common.BatchUpdateEnabled {
		mu := lockQuotaShard(id)
		defer mu.Unlock()
	}
	if ok, opSeq, batchErr := tryAddBatchRecordWithSeq(BatchUpdateTypeTokenQuota, id, -quota); batchErr != nil {
		return batchErr
	} else if ok {
		if common.RedisEnabled {
			if cacheErr := cacheDecrTokenQuotaAtSeq(id, key, int64(quota), opSeq); cacheErr != nil {
				markTokenRedisDirty(id)
				common.SysLog("failed to decrease token quota: " + cacheErr.Error())
			}
		}
		return nil
	}
	opSeq, err := runWithDirectTokenMutationSeq(id, func() error {
		return decreaseTokenQuota(id, quota)
	})
	if err != nil {
		if common.RedisEnabled {
			if delErr := invalidateTokenCache(id, key); delErr != nil {
				markTokenRedisDirty(id)
			}
		}
		return err
	}
	if common.RedisEnabled {
		if cacheErr := cacheDecrTokenQuotaAtSeq(id, key, int64(quota), opSeq); cacheErr != nil {
			markTokenRedisDirty(id)
			common.SysLog("failed to decrease token quota: " + cacheErr.Error())
		}
	}
	return nil
}

// PreConsumeTokenRemainQuota atomically verifies token status & remaining quota (unless unlimited)
// and deducts quota in Redis and/or DB. On insufficient quota it returns (currentRemaining, ErrInsufficientTokenQuota).
func PreConsumeTokenRemainQuota(id int, key string, quota int, unlimited bool) (int, error) {
	return ReserveTokenRemainQuotaWithOverdraft(id, key, quota, 0, unlimited)
}

// ReserveTokenRemainQuotaWithOverdraft atomically verifies token status and (remain_quota - quota) >= -maxOverdraft
// (unless unlimited) and deducts quota.
func ReserveTokenRemainQuotaWithOverdraft(id int, key string, quota int, maxOverdraft int, unlimited bool) (int, error) {
	if quota < 0 {
		return 0, errors.New("quota 不能为负数！")
	}
	if maxOverdraft < 0 {
		maxOverdraft = 0
	}
	minAfter := -maxOverdraft
	rawKey := normalizeRawTokenKey(key)
	if quota == 0 {
		if unlimited {
			return 0, nil
		}
		token, err := GetTokenByKey(rawKey, false)
		if err != nil {
			return 0, err
		}
		if !token.UnlimitedQuota && token.RemainQuota <= minAfter {
			return token.RemainQuota, ErrInsufficientTokenQuota
		}
		return token.RemainQuota, nil
	}

	minBefore := quota - maxOverdraft

	conditionalDBTokenDeduct := func() (Token, bool, error) {
		// A stale session or restored Redis hash may still say "unlimited".
		// Only the current database row can waive the balance floor.
		query := DB.Model(&Token{}).Where("id = ? AND status = ?", id, common.TokenStatusEnabled).
			Where("(unlimited_quota = ? OR remain_quota - batch_reserved >= ?)", true, minBefore)
		res := query.Updates(map[string]interface{}{
			"remain_quota":  gorm.Expr("remain_quota - ?", quota),
			"used_quota":    gorm.Expr("used_quota + ?", quota),
			"accessed_time": common.GetTimestamp(),
		})
		if res.Error != nil {
			return Token{}, false, res.Error
		}
		if res.RowsAffected == 0 {
			dbToken, _, _, dbErr := readConsistentTokenSnapshot(id)
			return dbToken, false, dbErr
		}
		return Token{}, true, nil
	}

	enforceFloor := !unlimited
	if common.RedisEnabled && isTokenRedisDirty(id) {
		if delErr := invalidateTokenCache(id, rawKey); delErr == nil {
			clearTokenRedisDirty(id)
		}
	}
	// Redis can restore an older, valid-looking hash without returning any
	// errors. Confirm a batch reservation against SQL plus the local ledger.
	held := false
	var cachedRemaining int
	releaseHold := func() {
		if held {
			held = false
			releaseTokenInFlightRedisHold(id, quota)
		}
	}
	invalidate := func() {
		if !common.RedisEnabled {
			return
		}
		if err := invalidateTokenCache(id, rawKey); err != nil {
			markTokenRedisDirty(id)
		} else {
			clearTokenRedisDirty(id)
		}
	}
	if common.RedisEnabled && !isTokenRedisDirty(id) {
		cacheKey := fmt.Sprintf("token:%s", common.GenerateHMAC(rawKey))
		if !isTokenRedisDirty(id) {
			defer releaseHold()
			var balance int64
			var err error
			status := common.RedisQuotaCacheMiss
			if common.QuotaHashMayExist(cacheKey) && addTokenInFlightRedisHold(id, quota) {
				held = true
				status, balance, err = cacheAtomicDecrTokenQuotaWithMin(id, rawKey, int64(quota), enforceFloor, int64(minAfter))
			}
			if err == nil && status == common.RedisQuotaCacheMiss {
				releaseHold()
				refillMu := lockQuotaShard(id)
				fill := common.BeginQuotaCacheFill(cacheKey)
				readEpoch := currentTokenCacheEpoch(id)
				dbToken, _, snapSeq, dbErr := readConsistentTokenSnapshot(id)
				if dbErr != nil {
					refillMu.Unlock()
					return 0, dbErr
				}
				enforceFloor = !dbToken.UnlimitedQuota
				clearInvalidTokenNegativeCache(rawKey)
				dbToken.Clean()
				fill.Publish(&dbToken, readEpoch, snapSeq, quotaSnapshotGuard(id, true, readEpoch, snapSeq), "RemainQuota", "UsedQuota")
				refillMu.Unlock()
				if fill != nil && addTokenInFlightRedisHold(id, quota) {
					held = true
					status, balance, err = cacheAtomicDecrTokenQuotaWithMin(id, rawKey, int64(quota), enforceFloor, int64(minAfter))
				}
			}
			if err == nil {
				switch status {
				case common.RedisQuotaStatusMismatch:
					return 0, ErrTokenInvalid
				case common.RedisQuotaInsufficient:
					return int(balance), ErrInsufficientTokenQuota
				case common.RedisQuotaDeductOK:
					cachedRemaining = int(balance)
				}
			} else {
				markTokenRedisDirty(id)
				common.SysLog("redis quota reserve fallback: " + err.Error())
			}
			if err != nil || status != common.RedisQuotaDeductOK {
				releaseHold()
			}
		}
	}

	if held {
		queued, _, batchErr := enqueueQuotaDeltaReleasingHold(BatchUpdateTypeTokenQuota, id, -quota, quota, &minAfter)
		if batchErr != nil {
			invalidate()
			if errors.Is(batchErr, ErrInsufficientTokenQuota) {
				token, remaining, _, err := readConsistentTokenSnapshot(id)
				if err != nil {
					return 0, err
				}
				if token.Status != common.TokenStatusEnabled {
					return 0, ErrTokenInvalid
				}
				return remaining, batchErr
			}
			return 0, batchErr
		}
		if queued {
			held = false
			bumpTokenCacheEpoch(id)
			return cachedRemaining, nil
		}
	}

	if shouldUseBatchQueue() {
		enqueued, nextRemain, batchErr := func() (bool, int, error) {
			mu := lockQuotaShard(id)
			defer mu.Unlock()

			if !shouldUseBatchQueue() {
				return false, 0, nil
			}
			dbToken, available, _, err := readConsistentTokenSnapshotInternal(id, !held)
			if err != nil {
				return false, 0, err
			}
			if dbToken.Status != common.TokenStatusEnabled {
				return false, 0, ErrTokenInvalid
			}
			if !dbToken.UnlimitedQuota && ((maxOverdraft == 0 && available <= 0) || available < minBefore) {
				return false, available, ErrInsufficientTokenQuota
			}
			queued, _, err := enqueueQuotaDeltaReleasingHold(BatchUpdateTypeTokenQuota, id, -quota, 0, &minAfter)
			if errors.Is(err, ErrInsufficientTokenQuota) {
				_, remaining, _, readErr := readConsistentTokenSnapshot(id)
				if readErr != nil {
					return false, 0, readErr
				}
				return false, remaining, err
			}
			if !queued || err != nil {
				return false, 0, err
			}
			remaining := available - quota
			invalidate()
			releaseHold()
			return true, remaining, nil
		}()
		if batchErr != nil {
			if held {
				invalidate()
			}
			return nextRemain, batchErr
		}
		if enqueued {
			return nextRemain, nil
		}
	}

	if hasUnflushedDebitOnShutdown(BatchUpdateTypeTokenQuota, id) {
		if held {
			invalidate()
		}
		return 0, errors.New("quota debit pending during shutdown")
	}
	dbToken, ok, dbErr := conditionalDBTokenDeduct()
	if dbErr != nil {
		if held {
			invalidate()
		}
		return 0, dbErr
	}
	if !ok {
		invalidate()
		if dbToken.Status != common.TokenStatusEnabled {
			return 0, ErrTokenInvalid
		}
		return dbToken.RemainQuota, ErrInsufficientTokenQuota
	}
	if held {
		bumpTokenCacheEpoch(id)
		return cachedRemaining, nil
	}
	invalidate()
	return 0, nil
}

// DeductTokenQuotaCappedAtOverdraft settles an admitted request. The current
// database row determines its limit, even if the session flag is stale.
func DeductTokenQuotaCappedAtOverdraft(id int, key string, requestedDelta int, maxOverdraft int, _ bool) (int, error) {
	if requestedDelta <= 0 {
		return 0, nil
	}
	token := settlementToken{id: id, key: key}
	var charged int
	err := token.run(func(tx *gorm.DB) error {
		var err error
		charged, err = token.debit(tx, 0, requestedDelta, maxOverdraft, true, false)
		return err
	})
	if err != nil {
		return 0, err
	}
	return charged, nil
}

func decreaseTokenQuota(id int, quota int) (err error) {
	res := DB.Unscoped().Model(&Token{}).Where("id = ?", id).Updates(
		map[string]interface{}{
			"remain_quota":  gorm.Expr("remain_quota - ?", quota),
			"used_quota":    gorm.Expr("used_quota + ?", quota),
			"accessed_time": common.GetTimestamp(),
		},
	)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errBatchTargetNotFound
	}
	return nil
}

// CountUserTokens returns total number of tokens for the given user, used for pagination
func CountUserTokens(userId int) (int64, error) {
	var total int64
	err := DB.Model(&Token{}).Where("user_id = ?", userId).Count(&total).Error
	return total, err
}

// BatchDeleteTokens 删除指定用户的一组令牌，返回成功删除数量
func BatchDeleteTokens(ids []int, userId int) (int, error) {
	if len(ids) == 0 {
		return 0, errors.New("ids 不能为空！")
	}

	tx := DB.Begin()

	var tokens []Token
	if err := tx.Where("user_id = ? AND id IN (?)", userId, ids).Find(&tokens).Error; err != nil {
		tx.Rollback()
		return 0, err
	}

	if err := tx.Where("user_id = ? AND id IN (?)", userId, ids).Delete(&Token{}).Error; err != nil {
		tx.Rollback()
		return 0, err
	}

	// A lost commit reply can still mean all rows were deleted.
	commitErr := tx.Commit().Error
	if err := invalidateTokensCache(tokens); err != nil {
		common.SysLog("failed to invalidate batch-deleted token caches: " + err.Error())
	}
	if commitErr != nil {
		return 0, commitErr
	}

	return len(tokens), nil
}

func GetTokenKeysByIds(ids []int, userId int) ([]Token, error) {
	var tokens []Token
	err := DB.Select("id", commonKeyCol).
		Where("user_id = ? AND id IN (?)", userId, ids).
		Find(&tokens).Error
	return tokens, err
}

// InvalidateUserTokensCache 清理指定用户所有令牌在 Redis 中的缓存，
// 配合 InvalidateUserCache 使用，可在用户被禁用/删除时立即阻断其令牌的请求。
// 下一次请求将从数据库重新加载令牌及用户状态，从而立即识别出被禁用的用户。
func InvalidateUserTokensCache(userId int) error {
	if !common.RedisEnabled {
		return nil
	}
	if userId <= 0 {
		return errors.New("userId 无效")
	}
	var tokens []Token
	if err := DB.Unscoped().
		Select("id", commonKeyCol).
		Where("user_id = ?", userId).
		Find(&tokens).Error; err != nil {
		return err
	}
	return invalidateTokensCache(tokens)
}

func invalidateTokensCache(tokens []Token) error {
	var firstErr error
	for _, t := range tokens {
		if !common.RedisEnabled {
			clearInvalidTokenNegativeCache(t.Key)
			continue
		}
		if t.Key == "" {
			if t.Id > 0 {
				markTokenRedisDirty(t.Id)
			}
			continue
		}
		if err := invalidateTokenCache(t.Id, t.Key); err != nil {
			markTokenRedisDirtyWithKey(t.Id, t.Key)
			if firstErr == nil {
				firstErr = err
			}
		} else {
			clearTokenRedisDirty(t.Id)
		}
	}
	return firstErr
}
