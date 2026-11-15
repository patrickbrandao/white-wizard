package drift

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// TestRunRedirectNotFollowed (report 505): a real side answering 3xx is
// not followed, with the default and with an injected Client (which is
// not changed); the 3xx is compared like any other answer.
func TestRunRedirectNotFollowed(t *testing.T) {
	upstream := startEmbedded(t)
	var hits atomic.Int64
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer elsewhere.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+r.URL.RequestURI(), http.StatusFound)
	}))
	defer redirector.Close()
	injected := &http.Client{}
	for name, client := range map[string]*http.Client{"default": nil, "injected": injected} {
		rep, err := Run(context.Background(), Options{
			Providers: []string{ProviderOpenAI}, Probes: []string{ProbeModels},
			Keys: map[string]string{ProviderOpenAI: sentinel}, BaseURLs: map[string]string{ProviderOpenAI: redirector.URL},
			WWZURL: upstream.URL, BudgetFile: t.TempDir() + "/s.json", Client: client,
		})
		if err != nil {
			t.Fatal(err)
		}
		pr := providerReport(t, rep, ProviderOpenAI).Probes[0]
		if pr.RealStatus != http.StatusFound || pr.Status != StatusDrift || len(pr.Divergences) == 0 {
			t.Errorf("%s: %+v", name, pr)
		}
	}
	if hits.Load() != 0 || injected.CheckRedirect != nil {
		t.Fatalf("redirect followed %d times; injected client changed: %v", hits.Load(), injected.CheckRedirect != nil)
	}
}

// TestRunResponsesStreamUsage (report 505): the cost of responses_stream
// comes from the usage of the stream, not from the estimate.
func TestRunResponsesStreamUsage(t *testing.T) {
	upstream := startEmbedded(t)
	urls, _ := fakes(t, upstream, map[string]mutation{
		ProviderOpenAI: func(probe string, _ *int, _ http.Header, body []byte) []byte {
			if probe != ProbeResponsesStream {
				return body
			}
			return []byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":1000000,\"output_tokens\":0}}}\n\n")
		},
	})
	rep, err := Run(context.Background(), Options{
		Providers: []string{ProviderOpenAI}, Probes: []string{ProbeResponsesStream},
		Keys: map[string]string{ProviderOpenAI: sentinel}, BaseURLs: urls, WWZURL: upstream.URL,
		BudgetFile: t.TempDir() + "/s.json",
	})
	if err != nil {
		t.Fatal(err)
	}
	// 1M input tokens of gpt-4o-mini at US$ 0.15/M.
	if got := providerReport(t, rep, ProviderOpenAI).SpendUSD; math.Abs(got-0.15) > 1e-9 {
		t.Fatalf("spend %v, want 0.15", got)
	}
}

// TestRunBudget (report 505): NaN, ±Inf and negative budgets are refused;
// NoSpend (the --budget-usd 0 of the CLI) reaches no real provider.
func TestRunBudget(t *testing.T) {
	for _, b := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -0.5} {
		rep, err := Run(context.Background(), Options{BudgetUSD: b})
		if rep != nil || !errors.Is(err, ErrUsage) || !strings.Contains(err.Error(), "--budget-usd") {
			t.Errorf("%v: %v", b, err)
		}
	}
	upstream := startEmbedded(t)
	urls, fs := fakes(t, upstream, nil)
	rep, err := Run(context.Background(), Options{
		Keys: allKeys(sentinel), BaseURLs: urls, WWZURL: upstream.URL, NoSpend: true,
		BudgetFile: t.TempDir() + "/none/s.json",
	})
	if err != nil || ExitCode(rep, err) != ExitOK {
		t.Fatalf("%v %+v", err, rep)
	}
	for _, p := range rep.Providers {
		want := ReasonBudgetExhausted
		if !slices.Contains(DefaultProviders, p.Provider) {
			want = ReasonNotSelected
		}
		if p.Status != StatusSkipped || p.Reason != want || p.SpendUSD != 0 {
			t.Errorf("%s: %s/%s", p.Provider, p.Status, p.Reason)
		}
	}
	for name, f := range fs {
		if len(f.seen) != 0 {
			t.Errorf("%s: %d requests reached the real side", name, len(f.seen))
		}
	}
}
