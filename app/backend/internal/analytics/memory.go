package analytics

import (
	"context"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/telemetry"
)

// KeyBudgetRecord represents an active key's budget and spend for a billing month in MemoryReader.
type KeyBudgetRecord struct {
	BillingMonth          string
	MonthlyBudgetMicroUSD int64
	SpentMicroUSD         int64
}

// MemoryReader is an in-memory Reader implementation for deterministic unit and HTTP tests.
type MemoryReader struct {
	mu      sync.RWMutex
	events  []telemetry.Event
	budgets []KeyBudgetRecord
}

// NewMemoryReader constructs a MemoryReader seeded with events and key budget records.
func NewMemoryReader(events []telemetry.Event, budgets []KeyBudgetRecord) *MemoryReader {
	evCopy := make([]telemetry.Event, len(events))
	copy(evCopy, events)
	budCopy := make([]KeyBudgetRecord, len(budgets))
	copy(budCopy, budgets)
	return &MemoryReader{events: evCopy, budgets: budCopy}
}

func isErrorEvent(ev telemetry.Event) bool {
	return ev.StatusCode >= 400 || ev.Outcome != telemetry.OutcomeSuccess
}

func percentileInt64(values []int64, p float64) int64 {
	if len(values) == 0 {
		return 0
	}
	sorted := make([]int64, len(values))
	copy(sorted, values)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	if len(sorted) == 1 {
		return sorted[0]
	}
	pos := p * float64(len(sorted)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	frac := pos - float64(lo)
	return int64(math.Round(float64(sorted[lo]) + frac*float64(sorted[hi]-sorted[lo])))
}

// Overview computes metrics over in-memory events and budgets matching q.
func (m *MemoryReader) Overview(_ context.Context, q OverviewQuery) (OverviewResult, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	res := OverviewResult{
		Window: OverviewWindow{
			From:           q.From.UTC(),
			To:             q.To.UTC(),
			Preset:         q.Preset,
			BucketInterval: q.BucketInterval,
		},
		Breakdowns: OverviewBreakdowns{
			ByProvider: []ProviderBreakdown{},
			ByModel:    []ModelBreakdown{},
			ByStatus:   []StatusBreakdown{},
		},
		Timeseries: []TimeseriesBucket{},
	}

	type provAcc struct {
		requests  int64
		errors    int64
		cost      int64
		latencies []int64
	}
	type modelAcc struct {
		requests int64
		errors   int64
		cost     int64
		tokens   int64
	}
	type tsAcc struct {
		requests  int64
		errors    int64
		fallbacks int64
		cost      int64
		tokens    int64
		latencies []int64
	}

	var allLatencies []int64
	byProv := make(map[string]*provAcc)
	byModel := make(map[string]*modelAcc)
	byStatus := make(map[int]int64)
	byBucket := make(map[time.Time]*tsAcc)

	for _, ev := range m.events {
		ts := ev.Timestamp.UTC()
		if ts.Before(q.From.UTC()) || !ts.Before(q.To.UTC()) {
			continue
		}
		res.Summary.TotalRequests++
		errEv := isErrorEvent(ev)
		if errEv {
			res.Summary.ErrorCount++
		}
		if ev.FallbackCount > 0 {
			res.Summary.FallbackCount++
		}
		res.Summary.TotalCostMicroUSD += ev.CostMicroUSD
		res.Summary.PromptTokens += int64(ev.PromptTokens)
		res.Summary.CompletionTokens += int64(ev.CompletionTokens)
		res.Summary.TotalTokens += int64(ev.TotalTokens)
		allLatencies = append(allLatencies, ev.LatencyMS)

		provName := ev.Provider
		if provName == "" {
			provName = "none"
		}
		pa, ok := byProv[provName]
		if !ok {
			pa = &provAcc{}
			byProv[provName] = pa
		}
		pa.requests++
		if errEv {
			pa.errors++
		}
		pa.cost += ev.CostMicroUSD
		pa.latencies = append(pa.latencies, ev.LatencyMS)

		modelName := ev.Model
		if modelName == "" {
			modelName = "unknown"
		}
		ma, ok := byModel[modelName]
		if !ok {
			ma = &modelAcc{}
			byModel[modelName] = ma
		}
		ma.requests++
		if errEv {
			ma.errors++
		}
		ma.cost += ev.CostMicroUSD
		ma.tokens += int64(ev.TotalTokens)

		byStatus[ev.StatusCode]++

		offset := ts.Sub(q.From.UTC())
		bucketIdx := offset / q.BucketDuration
		bucketStart := q.From.UTC().Add(bucketIdx * q.BucketDuration)
		ta, ok := byBucket[bucketStart]
		if !ok {
			ta = &tsAcc{}
			byBucket[bucketStart] = ta
		}
		ta.requests++
		if errEv {
			ta.errors++
		}
		if ev.FallbackCount > 0 {
			ta.fallbacks++
		}
		ta.cost += ev.CostMicroUSD
		ta.tokens += int64(ev.TotalTokens)
		ta.latencies = append(ta.latencies, ev.LatencyMS)
	}

	res.Summary.TotalCostUSD = MicroUSDToUSD(res.Summary.TotalCostMicroUSD)
	res.Summary.ErrorRate = roundRate(res.Summary.ErrorCount, res.Summary.TotalRequests)
	res.Summary.FallbackRate = roundRate(res.Summary.FallbackCount, res.Summary.TotalRequests)
	res.Summary.LatencyP50Ms = percentileInt64(allLatencies, 0.50)
	res.Summary.LatencyP95Ms = percentileInt64(allLatencies, 0.95)

	bs := BudgetSummary{BillingMonth: q.BillingMonth}
	for _, b := range m.budgets {
		if b.BillingMonth != q.BillingMonth || b.MonthlyBudgetMicroUSD <= 0 {
			continue
		}
		bs.ActiveKeysWithBudget++
		bs.TotalBudgetMicroUSD += b.MonthlyBudgetMicroUSD
		bs.TotalSpentMicroUSD += b.SpentMicroUSD
	}
	bs.TotalBudgetUSD = MicroUSDToUSD(bs.TotalBudgetMicroUSD)
	bs.TotalSpentUSD = MicroUSDToUSD(bs.TotalSpentMicroUSD)
	bs.UtilizationPct = roundPct(bs.TotalSpentMicroUSD, bs.TotalBudgetMicroUSD)
	res.Summary.BudgetSummary = bs

	for name, acc := range byProv {
		res.Breakdowns.ByProvider = append(res.Breakdowns.ByProvider, ProviderBreakdown{
			Provider:     name,
			Requests:     acc.requests,
			Errors:       acc.errors,
			CostMicroUSD: acc.cost,
			CostUSD:      MicroUSDToUSD(acc.cost),
			LatencyP95Ms: percentileInt64(acc.latencies, 0.95),
		})
	}
	sort.Slice(res.Breakdowns.ByProvider, func(i, j int) bool {
		if res.Breakdowns.ByProvider[i].Requests != res.Breakdowns.ByProvider[j].Requests {
			return res.Breakdowns.ByProvider[i].Requests > res.Breakdowns.ByProvider[j].Requests
		}
		return res.Breakdowns.ByProvider[i].Provider < res.Breakdowns.ByProvider[j].Provider
	})

	for name, acc := range byModel {
		res.Breakdowns.ByModel = append(res.Breakdowns.ByModel, ModelBreakdown{
			Model:        name,
			Requests:     acc.requests,
			Errors:       acc.errors,
			CostMicroUSD: acc.cost,
			CostUSD:      MicroUSDToUSD(acc.cost),
			TotalTokens:  acc.tokens,
		})
	}
	sort.Slice(res.Breakdowns.ByModel, func(i, j int) bool {
		if res.Breakdowns.ByModel[i].Requests != res.Breakdowns.ByModel[j].Requests {
			return res.Breakdowns.ByModel[i].Requests > res.Breakdowns.ByModel[j].Requests
		}
		return res.Breakdowns.ByModel[i].Model < res.Breakdowns.ByModel[j].Model
	})

	for code, count := range byStatus {
		res.Breakdowns.ByStatus = append(res.Breakdowns.ByStatus, StatusBreakdown{
			StatusCode:  code,
			StatusClass: StatusClassForCode(code),
			Requests:    count,
		})
	}
	sort.Slice(res.Breakdowns.ByStatus, func(i, j int) bool {
		return res.Breakdowns.ByStatus[i].StatusCode < res.Breakdowns.ByStatus[j].StatusCode
	})

	for ts, acc := range byBucket {
		res.Timeseries = append(res.Timeseries, TimeseriesBucket{
			Timestamp:    ts,
			Requests:     acc.requests,
			Errors:       acc.errors,
			Fallbacks:    acc.fallbacks,
			CostMicroUSD: acc.cost,
			CostUSD:      MicroUSDToUSD(acc.cost),
			LatencyP95Ms: percentileInt64(acc.latencies, 0.95),
			TotalTokens:  acc.tokens,
		})
	}
	sort.Slice(res.Timeseries, func(i, j int) bool {
		return res.Timeseries[i].Timestamp.Before(res.Timeseries[j].Timestamp)
	})

	return res, nil
}

// ListLogs filters, sorts (newest first), and paginates in-memory events.
func (m *MemoryReader) ListLogs(_ context.Context, q LogsQuery) (LogsPage, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var matched []telemetry.Event
	for _, ev := range m.events {
		if q.APIKeyID != "" && ev.APIKeyID != q.APIKeyID {
			continue
		}
		if q.Provider != "" && ev.Provider != q.Provider {
			continue
		}
		if q.Model != "" && ev.Model != q.Model {
			continue
		}
		if q.StatusCode != nil && ev.StatusCode != *q.StatusCode {
			continue
		}
		if q.StatusClass != "" && StatusClassForCode(ev.StatusCode) != q.StatusClass {
			continue
		}
		if q.PIIAction != "" {
			if q.PIIAction == "none" {
				if ev.PIIAction != "" && ev.PIIAction != "none" {
					continue
				}
			} else if ev.PIIAction != q.PIIAction {
				continue
			}
		}
		if q.RequestID != "" && ev.RequestID != q.RequestID {
			continue
		}
		ts := ev.Timestamp.UTC()
		if q.From != nil && ts.Before(q.From.UTC()) {
			continue
		}
		if q.To != nil && ts.After(q.To.UTC()) {
			continue
		}
		matched = append(matched, ev)
	}

	sort.Slice(matched, func(i, j int) bool {
		if !matched[i].Timestamp.Equal(matched[j].Timestamp) {
			return matched[i].Timestamp.After(matched[j].Timestamp)
		}
		return matched[i].EventID > matched[j].EventID
	})

	total := int64(len(matched))
	start := q.Offset
	if start > len(matched) {
		start = len(matched)
	}
	end := start + q.Limit
	if end > len(matched) {
		end = len(matched)
	}

	entries := make([]LogEntry, 0, end-start)
	for _, ev := range matched[start:end] {
		var piiTypes []string
		if len(ev.PIITypes) > 0 {
			piiTypes = make([]string, len(ev.PIITypes))
			copy(piiTypes, ev.PIITypes)
		}
		entries = append(entries, LogEntry{
			EventID:          ev.EventID,
			RequestID:        ev.RequestID,
			Timestamp:        ev.Timestamp.UTC(),
			TenantID:         ev.TenantID,
			APIKeyID:         ev.APIKeyID,
			APIKeyPrefix:     ev.APIKeyPrefix,
			Provider:         ev.Provider,
			Model:            ev.Model,
			Stream:           ev.Stream,
			StatusCode:       ev.StatusCode,
			Outcome:          ev.Outcome,
			ErrorType:        ev.ErrorType,
			ErrorCode:        ev.ErrorCode,
			PromptTokens:     ev.PromptTokens,
			CompletionTokens: ev.CompletionTokens,
			TotalTokens:      ev.TotalTokens,
			UsageSource:      ev.UsageSource,
			CostMicroUSD:     ev.CostMicroUSD,
			CostUSD:          MicroUSDToUSD(ev.CostMicroUSD),
			LatencyMS:        ev.LatencyMS,
			TTFTMS:           ev.TTFTMS,
			FallbackUsed:     ev.FallbackCount > 0,
			FallbackCount:    ev.FallbackCount,
			SkippedOpenCount: ev.SkippedOpenCount,
			PIIAction:        ev.PIIAction,
			PIIEntitiesCount: ev.PIIEntitiesCount,
			PIITypes:         piiTypes,
		})
	}

	return LogsPage{
		Data: entries,
		Pagination: LogsPagination{
			Limit:   q.Limit,
			Offset:  q.Offset,
			Total:   total,
			HasMore: int64(q.Offset+len(entries)) < total,
		},
	}, nil
}
