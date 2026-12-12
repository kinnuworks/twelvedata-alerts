package rule

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"tripwire/app/market/indicator"
)

// IndicatorSource serves indicator operands.
type IndicatorSource interface {
	Indicator(ind Indicator) (float64, bool)
}

// Indicator is {"indicator": {"name": "rsi", "interval": "5min", "time_period": 14}}. Any other keys
// are the indicator's parameters, passed to the API as they are; "output" picks one output of a
// multi-output indicator (macd_signal, upper_band, ...).
type Indicator struct {
	Name     string
	Every    string
	Output   string
	Numbers  map[string]float64
	Strings  map[string]string
	ParamKey string // canonical parameters, sorted
}

func (Indicator) Kind() string { return "indicator" }

func (i Indicator) Key() string {
	k := i.Name + "(" + i.Every
	if i.ParamKey != "" {
		k += "," + i.ParamKey
	}
	k += ")"
	if i.Output != "" {
		k += "." + i.Output
	}
	return k
}

func (i Indicator) Resolve(env Env) (float64, bool) {
	if s, ok := env.(IndicatorSource); ok {
		return s.Indicator(i)
	}
	return 0, false
}

// Daily reports whether the indicator reads daily candles.
func (i Indicator) Daily() bool { return i.Every == DailyInterval }

// SeriesKey identifies the indicator's state for one symbol: equal keys share one computation.
func (i Indicator) SeriesKey() string {
	k := i.Name + "(" + i.Every
	if i.ParamKey != "" {
		k += "," + i.ParamKey
	}
	return k + ")"
}

// QueryParams are the parameters sent to the API's indicator endpoint.
func (i Indicator) QueryParams() map[string]string {
	out := map[string]string{}
	for k, v := range i.Numbers {
		out[k] = strconv.FormatFloat(v, 'f', -1, 64)
	}
	for k, v := range i.Strings {
		out[k] = v
	}
	return out
}

var (
	paramNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	// paramTextRe is what a text parameter may hold: the API's words, such as close or SMA.
	paramTextRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,32}$`)
)

// engineParams are the indicator call's parameters the engine sets itself: a rule that set them
// would change which candles come back (outputsize 3 would empty a backtest).
var engineParams = map[string]bool{"symbol": true, "outputsize": true, "order": true, "timezone": true,
	"format": true, "apikey": true, "start_date": true, "end_date": true, "date": true, "dp": true}

// numericParam reports whether the API wants a number for parameter k (periods and deviations).
func numericParam(k string) bool {
	return strings.HasSuffix(k, "period") || k == "sd" || k == "multiplier" || k == "acceleration" || k == "maximum"
}

func init() {
	RegisterOperand("indicator", parseIndicator)
}

func parseIndicator(raw json.RawMessage, path string) (Operand, error) {
	obj, err := object(raw, path)
	if err != nil {
		return nil, errAt(path, `must be an object like {"name": "rsi", "interval": "5min", "time_period": 14}`)
	}
	ind := Indicator{Numbers: map[string]float64{}, Strings: map[string]string{}}
	if err := str(obj, "name", path, &ind.Name); err != nil {
		return nil, err
	}
	if err := str(obj, "interval", path, &ind.Every); err != nil {
		return nil, err
	}
	ind.Name = strings.ToLower(ind.Name)
	if !paramNameRe.MatchString(ind.Name) {
		return nil, errAt(path+".name", "%q isn't an indicator name; use the API's name, for example rsi, sma, macd", ind.Name)
	}
	if _, ok := StreamIntervals[ind.Every]; !ok && ind.Every != DailyInterval {
		return nil, errAt(path+".interval", "unsupported interval %q; supported: %s", ind.Every, strings.Join(SupportedIntervals(), ", "))
	}
	if o, ok := obj["output"]; ok {
		if err := json.Unmarshal(o, &ind.Output); err != nil || ind.Output == "" {
			return nil, errAt(path+".output", "must be the name of one output, for example macd_signal")
		}
	}
	names := make([]string, 0, len(obj))
	for k := range obj {
		if k == "name" || k == "interval" || k == "output" {
			continue
		}
		if !paramNameRe.MatchString(k) {
			return nil, errAt(path, "parameter %q isn't a valid parameter name", k)
		}
		if engineParams[k] {
			return nil, errAt(path+"."+k, "the engine sets %s itself; leave it out", k)
		}
		var f float64
		var s string
		switch {
		case isNull(obj[k]):
			return nil, errAt(path+"."+k, "must be a number or a string, not null; leave it out to use the default")
		case json.Unmarshal(obj[k], &f) == nil:
			if math.IsNaN(f) || math.IsInf(f, 0) {
				return nil, errAt(path+"."+k, "must be a finite number")
			}
			ind.Numbers[k] = f
		case json.Unmarshal(obj[k], &s) == nil:
			if numericParam(k) {
				return nil, errAt(path+"."+k, "must be a number")
			}
			if !paramTextRe.MatchString(s) {
				return nil, errAt(path+"."+k, "must be a short word such as close or SMA (letters, digits, _ . -)")
			}
			ind.Strings[k] = s
		default:
			return nil, errAt(path+"."+k, "must be a number or a string")
		}
		names = append(names, k)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, k := range names {
		if v, ok := ind.Numbers[k]; ok {
			parts = append(parts, k+"="+strconv.FormatFloat(v, 'g', -1, 64))
		} else {
			parts = append(parts, k+"="+ind.Strings[k])
		}
	}
	ind.ParamKey = strings.Join(parts, ",")
	if tp, ok := ind.Numbers["time_period"]; ok && (tp != float64(int(tp)) || tp < 1) {
		return nil, errAt(path+".time_period", "must be a whole number of at least 1")
	}
	if !ind.Daily() {
		if err := validateStream(ind, path); err != nil {
			return nil, err
		}
	} else if kind, ok := indicator.Lookup(ind.Name); ok && !kind.HasOutput(ind.Output) {
		return nil, errAt(path+".output", "%s has outputs %s", ind.Name, strings.Join(kind.Outputs, ", "))
	}
	return ind, nil
}

// validateStream checks an intraday indicator against what the engine computes from ticks.
func validateStream(ind Indicator, path string) error {
	kind, ok := indicator.Lookup(ind.Name)
	if !ok {
		return errAt(path+".name", "on intraday intervals the engine computes %s from the stream; %q is available on 1day", strings.Join(indicator.Names(), ", "), ind.Name)
	}
	if !kind.HasOutput(ind.Output) {
		return errAt(path+".output", "%s has outputs %s", ind.Name, strings.Join(kind.Outputs, ", "))
	}
	for k, v := range ind.Strings {
		if k == "series_type" && v == "close" {
			continue
		}
		return errAt(path+"."+k, "on intraday intervals %s takes only numeric parameters %s (series_type: close)", ind.Name, strings.Join(kind.Params, ", "))
	}
	for k := range ind.Numbers {
		if !kind.AcceptsParam(k) {
			return errAt(path+"."+k, "%s takes %s on intraday intervals", ind.Name, strings.Join(kind.Params, ", "))
		}
	}
	if _, err := kind.New(ind.Numbers); err != nil {
		return errAt(path, "%v", err)
	}
	return nil
}

func str(obj map[string]json.RawMessage, key, path string, dst *string) error {
	raw, ok := obj[key]
	if !ok {
		return errAt(path, "missing %q", key)
	}
	if err := json.Unmarshal(raw, dst); err != nil || *dst == "" {
		return errAt(path+"."+key, "must be a non-empty string")
	}
	return nil
}

// NewIndicatorState builds the engine's incremental computation for a stream indicator.
func NewIndicatorState(ind Indicator) (indicator.Indicator, error) {
	kind, ok := indicator.Lookup(ind.Name)
	if !ok {
		return nil, fmt.Errorf("indicator %q isn't computed on the stream", ind.Name)
	}
	return kind.New(ind.Numbers)
}
