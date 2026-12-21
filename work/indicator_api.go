package main

import (
	"math"
	"net/http"
	"strconv"
	"strings"
)

// apiIndicator is one configured indicator on the active chart.
type apiIndicator struct {
	ID       int64          `json:"id"`
	Key      string          `json:"key"`
	Name     string          `json:"name"`
	Params   []float64        `json:"params"`
	Source   string          `json:"source,omitempty"`
	Offset   int             `json:"offset"`
	Hidden   bool            `json:"hidden"`
	Broken   string          `json:"broken,omitempty"`
	Error    string          `json:"error,omitempty"`
	Ready    bool            `json:"ready"`
	Outputs  []apiIndOutput `json:"outputs"`
}

type apiIndOutput struct {
	Index  int           `json:"index"`
	Name   string         `json:"name"`
	Values []apiIndValue `json:"values"`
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
	From       int            `json:"from"`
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
			// Use the same display bars that seriesFor calculates against.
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
					Offset: ind.shift(), Hidden: ind.Hidden || ind.hiddenOnInterval(cl.interval),
					Outputs: make([]apiIndOutput, 0, len(k.plots)),
				}
				if k.broken != "" {
					item.Broken = k.broken
				}
				// VPVR is a visible-range profile, not a per-bar series.
				if k.key == "vpvr" {
					if profileFrom, profileTo, ok := a.visibleSpan(); ok {
						profile := a.vpvrProfile(ind, profileFrom, profileTo)
						if len(profile.Bins) > 0 && n > 0 {
							item.Ready = true
							last := apiIndValue{Index: n - 1, Time: chartBars[n-1].T}
							rows := []struct {
								name string
								value float64
							}{{"POC", profile.POC}}
							_, _, _, showVA := vpvrParams(ind)
							if showVA {
								rows = append(rows, struct {
									name string
									value float64
								}{"VAH", profile.VAH}, struct {
									name string
									value float64
								}{"VAL", profile.VAL})
							}
							for j, row := range rows {
								value := last
								value.Value = apiNumber(row.value)
								item.Outputs = append(item.Outputs, apiIndOutput{
									Index: j, Name: row.name, Values: []apiIndValue{value},
								})
							}
						}
					}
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

