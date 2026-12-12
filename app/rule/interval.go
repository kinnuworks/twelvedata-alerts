package rule

import (
	"sort"
	"time"
)

// DailyInterval is the interval of daily rules.
const DailyInterval = "1day"

// StreamIntervals are the candle intervals the engine builds from stream ticks.
var StreamIntervals = map[string]time.Duration{
	"1min":  time.Minute,
	"5min":  5 * time.Minute,
	"15min": 15 * time.Minute,
	"30min": 30 * time.Minute,
	"45min": 45 * time.Minute,
	"1h":    time.Hour,
	"2h":    2 * time.Hour,
	"4h":    4 * time.Hour,
}

// SupportedIntervals lists every interval a rule may use, shortest first.
func SupportedIntervals() []string {
	out := make([]string, 0, len(StreamIntervals)+1)
	for k := range StreamIntervals {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return StreamIntervals[out[i]] < StreamIntervals[out[j]] })
	return append(out, DailyInterval)
}
