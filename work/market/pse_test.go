package market

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"
)

// The API's days: NIKL's with a holiday filled in (12-08, flat and without
// volume), a share under 50 centavos, and the index, which has no volume.
const (
	pseNIKL = `{"events":[
{"type":"Candles","symbol":"NIKL","candleType":"d","open":3.5,"high":3.6,"low":3.4,"close":3.55,"volume":1000,"time":"2026-12-04T00:00:00Z","localtime":"2026-12-04T08:00:00","timeinSeconds":1796342400},
{"type":"Candles","symbol":"NIKL","candleType":"d","open":3.55,"high":3.7,"low":3.5,"close":3.6,"volume":2000,"time":"2026-12-07T00:00:00Z","localtime":"2026-12-07T08:00:00","timeinSeconds":1796601600},
{"type":"Candles","symbol":"NIKL","candleType":"d","open":3.6,"high":3.6,"low":3.6,"close":3.6,"volume":0,"time":"2026-12-08T00:00:00Z","localtime":"2026-12-08T08:00:00","timeinSeconds":1796688000},
{"type":"Candles","symbol":"NIKL","candleType":"d","open":3.59,"high":3.67,"low":3.5,"close":3.67,"volume":4995000,"time":"2026-12-09T00:00:00Z","localtime":"2026-12-09T08:00:00","timeinSeconds":1796774400}]}`
	pseRLT  = `{"events":[{"open":0.08,"high":0.093,"low":0.08,"close":0.093,"volume":100,"time":"2026-12-09T00:00:00Z"}]}`
	psePSEI = `{"events":[{"open":3271.51,"high":3271.51,"low":3271.51,"close":3271.51,"volume":0,"time":"1994-01-03T00:00:00Z"}]}`
)

// pseServer is the API, and what it was asked for: the share, and whether for
// its whole history.
func pseServer(t *testing.T) (PSE, func() []string) {
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		from, _ := strconv.ParseInt(q.Get("fromTime"), 10, 64)
		mu.Lock()
		asked = append(asked, fmt.Sprint(q.Get("symbol"), " ", q.Get("candleType"), " all=", from == 0))
		mu.Unlock()
		switch q.Get("symbol") {
		case "NIKL":
			fmt.Fprint(w, pseNIKL)
		case "RLT":
			fmt.Fprint(w, pseRLT)
		case "PSEI":
			fmt.Fprint(w, psePSEI)
		default:
			fmt.Fprint(w, `{"events":[]}`)
		}
	}))
	t.Cleanup(srv.Close)
	return PSE{HTTP: srv.Client(), Base: srv.URL}, func() []string { mu.Lock(); defer mu.Unlock(); return asked }
}

// Days as the API has them but the holidays it fills in, weeks from Monday
// and months made of them, one request for them all; nothing shorter than a
// day.
func TestPSEKlines(t *testing.T) {
	p, asked := pseServer(t)
	at := func(s string) int64 { return localAt(manila, s+" 09:30") }
	days, err := p.Klines(t.Context(), "PSE:NIKL", "1d", 0, 100)
	want := []Bar{
		{T: at("2026-12-04"), O: 3.5, H: 3.6, L: 3.4, C: 3.55, V: 1000},
		{T: at("2026-12-07"), O: 3.55, H: 3.7, L: 3.5, C: 3.6, V: 2000},
		{T: at("2026-12-09"), O: 3.59, H: 3.67, L: 3.5, C: 3.67, V: 4995000},
	}
	if err != nil || !slices.Equal(days, want) {
		t.Fatalf("days\n got %+v %v\nwant %+v", days, err, want)
	}
	weeks, err := p.Klines(t.Context(), "PSE:NIKL", "1w", 0, 100)
	if err != nil || len(weeks) != 2 || weeks[1] != (Bar{T: at("2026-12-07"), O: 3.55, H: 3.7, L: 3.5, C: 3.67, V: 4997000}) {
		t.Errorf("weeks %+v %v", weeks, err)
	}
	if months, err := p.Klines(t.Context(), "PSE:NIKL", "1M", 0, 100); err != nil || len(months) != 1 || months[0].V != 4998000 {
		t.Errorf("months %+v %v", months, err)
	}
	if older, err := p.Klines(t.Context(), "PSE:NIKL", "1d", at("2026-12-09")-1, 1); err != nil || len(older) != 1 || older[0] != want[1] {
		t.Errorf("before the 9th %+v %v", older, err)
	}
	if got := asked(); !slices.Equal(got, []string{"NIKL 1D all=true"}) {
		t.Errorf("asked %q", got)
	}
	if _, err := p.Klines(t.Context(), "PSE:NIKL", "1h", 0, 10); err == nil {
		t.Error("an hour's bars of a feed of days")
	}
	if ix, err := p.Klines(t.Context(), "PSE:PSEI", "1d", 0, 10); err != nil || len(ix) != 1 {
		t.Errorf("the index's days without volume %+v %v", ix, err)
	}
	if _, err := p.Klines(t.Context(), "PSE:NOSUCH", "1d", 0, 10); err == nil {
		t.Error("a share the API lacks")
	}
}

// Prices move from the close before, asked for by the newest days alone; the
// price step is fine enough for a share of centavos.
func TestPSEQuotesAndStream(t *testing.T) {
	p, asked := pseServer(t)
	got, err := p.Quotes(t.Context(), []string{"PSE:NIKL", "PSE:NOSUCH"})
	if err != nil || len(got) != 1 || got[0].Symbol != "PSE:NIKL" || got[0].Last != 3.67 || got[0].Open != 3.6 {
		t.Fatalf("quotes %+v %v", got, err)
	}
	if a := asked(); a[0] != "NIKL 1D all=false" {
		t.Errorf("asked %q", a)
	}
	syms, err := p.Symbols(t.Context(), "PSE:NIKL", "PSE:RLT", "PSE:PSEI")
	if err != nil || len(syms) != 3 || syms[0].Tick != 0.01 || syms[1].Tick != 0.001 || syms[2].Tick != 0.01 {
		t.Errorf("symbols %+v %v", syms, err)
	}
	week := make(chan Bar, 8)
	go p.Stream(t.Context(), "PSE:NIKL", "1w", func(b Bar, _ bool, _ int64) { week <- b })
	select {
	case b := <-week:
		if b.C != 3.67 || time.UnixMilli(b.T).In(manila).Weekday() != time.Monday {
			t.Errorf("the week streamed %+v", b)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no bar")
	}
}

// Every listed share is one OpenBar can name, once.
func TestManilaList(t *testing.T) {
	seen := map[string]bool{}
	for _, in := range Manila {
		if got, ok := InstrumentOf(in.ID); !ok || got != in || seen[in.ID] || in.Name == "" {
			t.Errorf("%+v, listed as %+v", in, got)
		}
		seen[in.ID] = true
	}
	if len(seen) < 280 || !seen["PSE:NIKL"] || !seen["PSE:GMA7"] {
		t.Errorf("%d shares", len(seen))
	}
}
