package perfmetrics

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/perf_metrics_setting"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/go-redis/redis/v8"
)

var hotBuckets sync.Map
var monitorBuckets sync.Map

// seriesSchema is a stable client cache/schema marker. Do not change it when
// hiding fields or making response-only privacy hardening changes.
const seriesSchema = "dbcd0a3c01b55203"

func Init() {
	go flushLoop()
}

func RecordRelaySample(info *relaycommon.RelayInfo, success bool, outputTokens int64) {
	if info == nil {
		return
	}
	now := time.Now()
	hasTtft := info.IsStream && info.HasSendResponse()
	ttftMs := int64(0)
	if hasTtft {
		ttftMs = info.FirstResponseTime.Sub(info.StartTime).Milliseconds()
	}
	latencyMs := now.Sub(info.StartTime).Milliseconds()
	generationMs := latencyMs
	if hasTtft {
		generationMs = now.Sub(info.FirstResponseTime).Milliseconds()
	}
	if generationMs <= 0 {
		generationMs = latencyMs
	}
	sample := Sample{
		Model:        info.OriginModelName,
		Group:        info.UsingGroup,
		LatencyMs:    latencyMs,
		TtftMs:       ttftMs,
		HasTtft:      hasTtft,
		Success:      success,
		OutputTokens: outputTokens,
		GenerationMs: generationMs,
	}
	// Snapshot relay fields before the request is released. Only the optional
	// Redis write requires background work.
	if common.RedisEnabled && common.RDB != nil {
		gopool.Go(func() { Record(sample) })
		return
	}
	Record(sample)
}

func Record(sample Sample) {
	setting := perf_metrics_setting.GetSetting()
	if !setting.Enabled || sample.Model == "" {
		return
	}
	if sample.Group == "" {
		sample.Group = "default"
	}
	if sample.LatencyMs < 0 {
		sample.LatencyMs = 0
	}

	nowTs := time.Now().Unix()
	key := bucketKey{
		model:    sample.Model,
		group:    sample.Group,
		bucketTs: bucketStart(nowTs),
	}
	actual, _ := hotBuckets.LoadOrStore(key, &atomicBucket{})
	actual.(*atomicBucket).add(sample)

	monitorKey := monitorBucketKey{
		model:    sample.Model,
		bucketTs: minuteBucketStart(nowTs),
	}
	monitorActual, _ := monitorBuckets.LoadOrStore(monitorKey, &atomicMonitorBucket{})
	monitorActual.(*atomicMonitorBucket).add(sample.Success)
	recordRedis(key, monitorKey.bucketTs, sample)
}

func QueryMonitor(windowMinutes int) MonitorResult {
	if windowMinutes <= 0 {
		windowMinutes = 15
	}
	if windowMinutes > 60 {
		windowMinutes = 60
	}

	nowTs := time.Now().Unix()
	endBucketTs := minuteBucketStart(nowTs)
	startBucketTs := endBucketTs - int64(windowMinutes-1)*60
	buckets, redisLoaded := loadRedisMonitorBuckets(startBucketTs, endBucketTs)
	if !redisLoaded {
		buckets = loadLocalMonitorBuckets(startBucketTs, endBucketTs)
	}

	return buildMonitorResult(buckets, windowMinutes, startBucketTs, nowTs)
}

func buildMonitorResult(buckets map[string]map[int64]counters, windowMinutes int, startTs int64, nowTs int64) MonitorResult {
	models := make([]MonitorModel, 0, len(buckets))
	for modelName, minuteBuckets := range buckets {
		total := counters{}
		timeline := make([]MonitorMinutePoint, 0, windowMinutes)
		for offset := 0; offset < windowMinutes; offset++ {
			minuteTs := startTs + int64(offset)*60
			value := minuteBuckets[minuteTs]
			total.requestCount += value.requestCount
			total.successCount += value.successCount

			point := MonitorMinutePoint{
				Ts:           minuteTs,
				RequestCount: value.requestCount,
			}
			if value.requestCount > 0 {
				rate := math.Round(successRate(value)*100) / 100
				point.SuccessRate = &rate
			}
			timeline = append(timeline, point)
		}
		if total.requestCount == 0 {
			continue
		}
		models = append(models, MonitorModel{
			ModelName:    modelName,
			SuccessRate:  math.Round(successRate(total)*100) / 100,
			RequestCount: total.requestCount,
			Timeline:     timeline,
		})
	}
	sort.Slice(models, func(i, j int) bool {
		if models[i].SuccessRate != models[j].SuccessRate {
			return models[i].SuccessRate < models[j].SuccessRate
		}
		return models[i].ModelName < models[j].ModelName
	})

	return MonitorResult{
		WindowMinutes: windowMinutes,
		WindowStart:   startTs,
		WindowEnd:     nowTs,
		RefreshedAt:   nowTs,
		Models:        models,
	}
}

func loadLocalMonitorBuckets(startTs int64, endTs int64) map[string]map[int64]counters {
	buckets := map[string]map[int64]counters{}
	monitorBuckets.Range(func(key, value any) bool {
		monitorKey := key.(monitorBucketKey)
		if monitorKey.bucketTs < startTs || monitorKey.bucketTs > endTs {
			return true
		}
		if _, ok := buckets[monitorKey.model]; !ok {
			buckets[monitorKey.model] = map[int64]counters{}
		}
		buckets[monitorKey.model][monitorKey.bucketTs] = value.(*atomicMonitorBucket).snapshot()
		return true
	})
	return buckets
}

func loadRedisMonitorBuckets(startTs int64, endTs int64) (map[string]map[int64]counters, bool) {
	if !common.RedisEnabled || common.RDB == nil {
		return nil, false
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	minuteCount := int((endTs-startTs)/60) + 1
	requestCommands := make([]*redis.StringStringMapCmd, 0, minuteCount)
	successCommands := make([]*redis.StringStringMapCmd, 0, minuteCount)
	pipe := common.RDB.Pipeline()
	for minuteTs := startTs; minuteTs <= endTs; minuteTs += 60 {
		requestCommands = append(requestCommands, pipe.HGetAll(ctx, monitorRedisKey("req", minuteTs)))
		successCommands = append(successCommands, pipe.HGetAll(ctx, monitorRedisKey("ok", minuteTs)))
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, false
	}

	buckets := map[string]map[int64]counters{}
	for index, requestCommand := range requestCommands {
		minuteTs := startTs + int64(index)*60
		requests := requestCommand.Val()
		successes := successCommands[index].Val()
		for modelName, rawCount := range requests {
			requestCount, _ := strconv.ParseInt(rawCount, 10, 64)
			if requestCount <= 0 {
				continue
			}
			if _, ok := buckets[modelName]; !ok {
				buckets[modelName] = map[int64]counters{}
			}
			successCount, _ := strconv.ParseInt(successes[modelName], 10, 64)
			buckets[modelName][minuteTs] = counters{
				requestCount: requestCount,
				successCount: successCount,
			}
		}
	}
	return buckets, true
}

func Query(params QueryParams) (QueryResult, error) {
	if params.Hours <= 0 {
		params.Hours = 24
	}
	if params.Hours > 24*30 {
		params.Hours = 24 * 30
	}
	endTs := time.Now().Unix()
	startTs := endTs - int64(params.Hours)*3600
	allowedGroups := allowedGroupSet(params.AllowedGroups)
	if params.Group != "" && allowedGroups != nil {
		if _, ok := allowedGroups[params.Group]; !ok {
			return QueryResult{
				ModelName:    params.Model,
				SeriesSchema: seriesSchema,
				Groups:       []GroupResult{},
			}, nil
		}
	}

	merged := map[bucketKey]counters{}
	rows, err := model.GetPerfMetrics(params.Model, params.Group, startTs, endTs)
	if err != nil {
		return QueryResult{}, err
	}
	for _, row := range rows {
		if allowedGroups != nil {
			if _, ok := allowedGroups[row.Group]; !ok {
				continue
			}
		}
		mergeCounters(merged, bucketKey{
			model:    row.ModelName,
			group:    row.Group,
			bucketTs: row.BucketTs,
		}, counters{
			requestCount:   row.RequestCount,
			successCount:   row.SuccessCount,
			totalLatencyMs: row.TotalLatencyMs,
			ttftSumMs:      row.TtftSumMs,
			ttftCount:      row.TtftCount,
			outputTokens:   row.OutputTokens,
			generationMs:   row.GenerationMs,
		})
	}

	hotBuckets.Range(func(key, value any) bool {
		k := key.(bucketKey)
		if k.model != params.Model || k.bucketTs < startTs || k.bucketTs > endTs {
			return true
		}
		if params.Group != "" && k.group != params.Group {
			return true
		}
		if allowedGroups != nil {
			if _, ok := allowedGroups[k.group]; !ok {
				return true
			}
		}
		mergeCounters(merged, k, value.(*atomicBucket).snapshot())
		return true
	})

	return buildQueryResult(params.Model, merged), nil
}

func QuerySummaryAll(hours int, groups []string) (SummaryAllResult, error) {
	if hours <= 0 {
		hours = 24
	}
	if hours > 24*30 {
		hours = 24 * 30
	}
	endTs := time.Now().Unix()
	startTs := endTs - int64(hours)*3600
	allowedGroups := allowedGroupSet(groups)

	rows, err := model.GetPerfMetricsSummaryBucketsAll(startTs, endTs, groups)
	if err != nil {
		return SummaryAllResult{}, err
	}

	totals := map[string]counters{}
	modelBuckets := map[string]map[int64]counters{}
	for _, row := range rows {
		value := counters{
			requestCount:   row.RequestCount,
			successCount:   row.SuccessCount,
			totalLatencyMs: row.TotalLatencyMs,
			outputTokens:   row.OutputTokens,
			generationMs:   row.GenerationMs,
		}
		mergeModelTotals(totals, row.ModelName, value)
		mergeModelBucket(modelBuckets, row.ModelName, row.BucketTs, value)
	}

	hotBuckets.Range(func(key, value any) bool {
		k := key.(bucketKey)
		if k.bucketTs < startTs || k.bucketTs > endTs {
			return true
		}
		if allowedGroups != nil {
			if _, ok := allowedGroups[k.group]; !ok {
				return true
			}
		}
		snap := value.(*atomicBucket).snapshot()
		if snap.requestCount == 0 {
			return true
		}
		mergeModelTotals(totals, k.model, snap)
		mergeModelBucket(modelBuckets, k.model, k.bucketTs, snap)
		return true
	})

	models := make([]ModelSummary, 0, len(totals))
	for name, total := range totals {
		if total.requestCount == 0 {
			continue
		}
		avgLatency := total.totalLatencyMs / total.requestCount
		successRate := float64(total.successCount) / float64(total.requestCount) * 100
		avgTps := 0.0
		if total.generationMs > 0 {
			avgTps = float64(total.outputTokens) / (float64(total.generationMs) / 1000.0)
		}
		models = append(models, ModelSummary{
			ModelName:          name,
			AvgLatencyMs:       avgLatency,
			SuccessRate:        math.Round(successRate*100) / 100,
			AvgTps:             math.Round(avgTps*100) / 100,
			RecentSuccessRates: recentSuccessRates(modelBuckets[name], 20),
			RequestCount:       total.requestCount,
		})
	}
	sort.Slice(models, func(i, j int) bool {
		return models[i].RequestCount > models[j].RequestCount
	})

	return SummaryAllResult{Models: models}, nil
}

func mergeModelTotals(totals map[string]counters, modelName string, value counters) {
	if value.requestCount == 0 {
		return
	}
	current := totals[modelName]
	current.requestCount += value.requestCount
	current.successCount += value.successCount
	current.totalLatencyMs += value.totalLatencyMs
	current.ttftSumMs += value.ttftSumMs
	current.ttftCount += value.ttftCount
	current.outputTokens += value.outputTokens
	current.generationMs += value.generationMs
	totals[modelName] = current
}

func mergeModelBucket(modelBuckets map[string]map[int64]counters, modelName string, bucketTs int64, value counters) {
	if value.requestCount == 0 {
		return
	}
	if _, ok := modelBuckets[modelName]; !ok {
		modelBuckets[modelName] = map[int64]counters{}
	}
	current := modelBuckets[modelName][bucketTs]
	current.requestCount += value.requestCount
	current.successCount += value.successCount
	current.totalLatencyMs += value.totalLatencyMs
	current.ttftSumMs += value.ttftSumMs
	current.ttftCount += value.ttftCount
	current.outputTokens += value.outputTokens
	current.generationMs += value.generationMs
	modelBuckets[modelName][bucketTs] = current
}

func recentSuccessRates(buckets map[int64]counters, limit int) []float64 {
	if len(buckets) == 0 || limit <= 0 {
		return nil
	}
	timestamps := make([]int64, 0, len(buckets))
	for ts := range buckets {
		timestamps = append(timestamps, ts)
	}
	sort.Slice(timestamps, func(i, j int) bool {
		return timestamps[i] < timestamps[j]
	})
	if len(timestamps) > limit {
		timestamps = timestamps[len(timestamps)-limit:]
	}
	rates := make([]float64, 0, len(timestamps))
	for _, ts := range timestamps {
		rates = append(rates, math.Round(successRate(buckets[ts])*100)/100)
	}
	return rates
}

func allowedGroupSet(groups []string) map[string]struct{} {
	if groups == nil {
		return nil
	}
	allowed := make(map[string]struct{}, len(groups))
	for _, group := range groups {
		allowed[group] = struct{}{}
	}
	return allowed
}

func bucketStart(ts int64) int64 {
	bucketSeconds := perf_metrics_setting.GetBucketSeconds()
	if bucketSeconds <= 0 {
		bucketSeconds = 3600
	}
	return ts - (ts % bucketSeconds)
}

func minuteBucketStart(ts int64) int64 {
	return ts - (ts % 60)
}

func mergeCounters(merged map[bucketKey]counters, key bucketKey, value counters) {
	if value.requestCount == 0 {
		return
	}
	current := merged[key]
	current.requestCount += value.requestCount
	current.successCount += value.successCount
	current.totalLatencyMs += value.totalLatencyMs
	current.ttftSumMs += value.ttftSumMs
	current.ttftCount += value.ttftCount
	current.outputTokens += value.outputTokens
	current.generationMs += value.generationMs
	merged[key] = current
}

func buildQueryResult(modelName string, merged map[bucketKey]counters) QueryResult {
	groupBuckets := map[string]map[int64]counters{}
	for key, value := range merged {
		if value.requestCount == 0 {
			continue
		}
		if _, ok := groupBuckets[key.group]; !ok {
			groupBuckets[key.group] = map[int64]counters{}
		}
		groupBuckets[key.group][key.bucketTs] = value
	}

	groups := make([]string, 0, len(groupBuckets))
	for group := range groupBuckets {
		groups = append(groups, group)
	}
	sort.Strings(groups)

	results := make([]GroupResult, 0, len(groups))
	for _, group := range groups {
		buckets := groupBuckets[group]
		timestamps := make([]int64, 0, len(buckets))
		for ts := range buckets {
			timestamps = append(timestamps, ts)
		}
		sort.Slice(timestamps, func(i, j int) bool {
			return timestamps[i] < timestamps[j]
		})

		total := counters{}
		series := make([]BucketPoint, 0, len(timestamps))
		for _, ts := range timestamps {
			value := buckets[ts]
			total.requestCount += value.requestCount
			total.successCount += value.successCount
			total.totalLatencyMs += value.totalLatencyMs
			total.ttftSumMs += value.ttftSumMs
			total.ttftCount += value.ttftCount
			total.outputTokens += value.outputTokens
			total.generationMs += value.generationMs
			series = append(series, bucketPoint(ts, value))
		}

		results = append(results, GroupResult{
			Group:        group,
			AvgTtftMs:    avg(total.ttftSumMs, total.ttftCount),
			AvgLatencyMs: avg(total.totalLatencyMs, total.requestCount),
			SuccessRate:  successRate(total),
			AvgTps:       avgTps(total),
			Series:       series,
		})
	}

	return QueryResult{
		ModelName:    modelName,
		SeriesSchema: seriesSchema,
		Groups:       results,
	}
}

func bucketPoint(ts int64, value counters) BucketPoint {
	return BucketPoint{
		Ts:           ts,
		AvgTtftMs:    avg(value.ttftSumMs, value.ttftCount),
		AvgLatencyMs: avg(value.totalLatencyMs, value.requestCount),
		SuccessRate:  successRate(value),
		AvgTps:       avgTps(value),
	}
}

func avg(sum int64, count int64) int64 {
	if count <= 0 {
		return 0
	}
	return sum / count
}

func successRate(value counters) float64 {
	if value.requestCount <= 0 {
		return 0
	}
	return float64(value.successCount) / float64(value.requestCount) * 100
}

func avgTps(value counters) float64 {
	if value.outputTokens <= 0 || value.generationMs <= 0 {
		return 0
	}
	return float64(value.outputTokens) / (float64(value.generationMs) / 1000)
}

func recordRedis(key bucketKey, monitorBucketTs int64, sample Sample) {
	if !common.RedisEnabled || common.RDB == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	redisKey := redisBucketKey(key)
	// Per-channel and global monitor buckets have independent Redis slots.
	pipe := common.RDB.Pipeline()
	pipe.HIncrBy(ctx, redisKey, "req", 1)
	if sample.Success {
		pipe.HIncrBy(ctx, redisKey, "ok", 1)
	}
	if sample.LatencyMs > 0 {
		pipe.HIncrBy(ctx, redisKey, "lat", sample.LatencyMs)
	}
	if sample.HasTtft && sample.TtftMs >= 0 {
		pipe.HIncrBy(ctx, redisKey, "ttft", sample.TtftMs)
		pipe.HIncrBy(ctx, redisKey, "ttft_n", 1)
	}
	if sample.OutputTokens > 0 && sample.GenerationMs > 0 {
		pipe.HIncrBy(ctx, redisKey, "out", sample.OutputTokens)
		pipe.HIncrBy(ctx, redisKey, "gen_ms", sample.GenerationMs)
	}
	pipe.Expire(ctx, redisKey, time.Hour)
	monitorRequestKey := monitorRedisKey("req", monitorBucketTs)
	monitorSuccessKey := monitorRedisKey("ok", monitorBucketTs)
	pipe.HIncrBy(ctx, monitorRequestKey, sample.Model, 1)
	if sample.Success {
		pipe.HIncrBy(ctx, monitorSuccessKey, sample.Model, 1)
	}
	pipe.Expire(ctx, monitorRequestKey, 30*time.Minute)
	pipe.Expire(ctx, monitorSuccessKey, 30*time.Minute)
	_, _ = pipe.Exec(ctx)
}

func monitorRedisKey(counter string, bucketTs int64) string {
	return fmt.Sprintf("perf:monitor:%s:%d", counter, bucketTs)
}

func mergeRedisActiveBuckets(merged map[bucketKey]counters, params QueryParams, startTs int64, endTs int64) {
	if !common.RedisEnabled || common.RDB == nil || params.Model == "" || params.Group == "" {
		return
	}
	active := bucketStart(time.Now().Unix())
	if active < startTs || active > endTs {
		return
	}
	key := bucketKey{model: params.Model, group: params.Group, bucketTs: active}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	values, err := common.RDB.HGetAll(ctx, redisBucketKey(key)).Result()
	if err != nil || len(values) == 0 {
		return
	}
	mergeCounters(merged, key, redisCounters(values))
}

func redisBucketKey(key bucketKey) string {
	return fmt.Sprintf("perf:%s:%s:%d", key.model, key.group, key.bucketTs)
}
