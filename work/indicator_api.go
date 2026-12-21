package main

import (
	"math"
	"net/http"
	"strconv"
	"strings"

	"candle/pine"
)

// apiIndicator is one configured indicator on the active chart.
type apiIndicator struct {
	ID       int64           `json:"id"`
	Key      string          `json:"key"`
	Name     string          `json:"name"`
	Params   []float64        `json:"params"`
	Source   string          `json:"source,omitempty"`
	Offset   int             `json:"offset"`
	Hidden   bool            `json:"hidden"`
	Broken   string          `json:"broken,omitempty"`
	Error    string          `json:"error,omitempty"`
	Ready    bool            `json:"ready"`
	Outputs  []apiIndOutput  `json:"outputs"`
}

type apiIndOutput struct {
	Index  int            `json:"index"`
	Name   string         `json:"name"`
	Values []apiIndValue  `json:"values"`
}

type apiIndValue struct {
	Index int      `json:"index"`
	Time  int64    `json:"time"`
	Value *float64 `json:"value"`
}

type apiIndicators struct {
	Symbol     string         `json:"symbol"`
	Interval   string         `json:"interval"`
	BarCount   int            `json:"barCount"`
	From       int             `json:"from"`
	To         int             `json:"to"`
	Indicators []apiIndicator `json:"indicators"`
}

func apiNumber(v float64) *float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}

// handleAPIIndicators returns calculated plot series for every indicator on
// the active chart. It deliberately uses the same seriesFor path as the
// chart, so native and Pine indicators share their normal update lifecycle.
func (a *application) handleAPIIndicators(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	history := false
	if raw := strings.TrimSpace(r.URL.Query().Get("history")); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "history must be true or false")
			return
		}
		history = v
	}
	includeHidden := true
	if raw := strings.TrimSpace(r.URL.Query().Get("includeHidden")); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "includeHidden must be true or false")
			return
		}
		includeHidden = v
	}
	limit := 500
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 5000 {
			writeAPIError(w, http.StatusBadRequest, "limit must be an integer from 1 to 5000")
			return
		}
		limit = n
	}

	var resp apiIndicators
	if err := a.callMain(r.Context(), func() {
		cl := a.activeCell()
		a.on(cl, func() {
			bars := a.displayBars()
			// displayBars also returns a brick size; the bars are the exact
			// sequence seriesFor calculates against.
			chartBars, _ := a.displayBars()
			n := len(chartBars)
			from, to := max(0, n-1), n
			if history {
				from = max(0, n-limit)
			}
			resp = apiIndicators{
				Symbol: cl.symbol, Interval: cl.interval, BarCount: n,
				From: from, To: to, Indicators: make([]apiIndicator, 0, len(a.indicators)),
			}
			_ = bars
			for i := range a.indicators {
				ind := &a.indicators[i]
				if !includeHidden && (ind.Hidden || ind.hiddenOnInterval(cl.interval)) {
					continue
				}
				k, ok := kindOf(ind.Kind)
				if !ok {
					continue
				}
				item := apiIndicator{
					ID: ind.ID, Key: ind.Kind, Name: k.short,
					Params: append([]float64(nil), ind.Params...), Source: ind.Source,
					Offset: ind.shift(), Hidden: ind.Hidden,
					Outputs: make([]apiIndOutput, 0, len(k.plots)),
				}
				if k.broken != "" {
					item.Broken = k.broken
				}
				// VPVR is calculated from the visible range rather than stored
				// as a per-bar series. It is exposed separately in a later
				// extension; never call seriesFor for its nil calc function.
				if k.key == "vpvr" {
					item.Error = "VPVR uses a visible-range profile, not a per-bar series"
					resp.Indicators = append(resp.Indicators, item)
					continue
				}
				if k.broken == "" {
					s := a.seriesFor(ind)
					if s != nil && s.vm != nil && s.vm.Err != nil {
						item.Error = s.vm.Err.Error()
					}
					if s != nil && len(s.out) > 0 && item.Error == "" {
						item.Ready = true
					}
					for j, plot := range k.plots {
						out := apiIndOutput{Index: j, Name: plot.name, Values: make([]apiIndValue, 0, to-from)}
						for barIndex := from; barIndex < to; barIndex++ {
							valueIndex := barIndex
							if k.script != nil {
								valueIndex -= plotShift(s, j)
							}
							var value float64
							if s != nil {
								value = s.at(j, valueIndex)
							} else {
								value = math.NaN()
							}
							out.Values = append(out.Values, apiIndValue{Index: barIndex, Time: chartBars[barIndex].T, Value: apiNumber(value)})
						}
						item.Outputs = append(item.Outputs, out)
					}
				}
				resp.Indicators = append(resp.Indicators, item)
			}
		})
	}); err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeAPIJSON(w, http.StatusOK, resp)
}

// Keep the Pine import explicit here: the API reports runtime errors without
// changing or suppressing the script's normal error handling.
var _ *pine.Machine
