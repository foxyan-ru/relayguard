// relayguard-eval runs a fixed prompt set against each provider THROUGH the
// gateway and prints pass rate, latency, cost and failure rate.
// It is a basic regression check, not a scientific benchmark.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Case struct {
	Prompt      string   `json:"prompt"`
	MustContain []string `json:"must_contain"`
	MinWords    int      `json:"min_words"`
}

func pass(c Case, answer string) bool {
	l := strings.ToLower(answer)
	for _, m := range c.MustContain {
		if !strings.Contains(l, strings.ToLower(m)) {
			return false
		}
	}
	return len(strings.Fields(answer)) >= c.MinWords
}

func main() {
	url := flag.String("url", "http://localhost:8080", "gateway base URL")
	key := flag.String("key", "demo-key", "tenant API key")
	dataset := flag.String("dataset", "evals/dataset.json", "eval cases")
	provs := flag.String("providers", "mock-cheap,mock-fast,mock-premium", "comma separated provider names to compare")
	minPass := flag.Float64("min-pass", 0, "exit 1 if any provider pass rate (0-1) is below this (for CI)")
	flag.Parse()

	raw, err := os.ReadFile(*dataset)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	var cases []Case
	if err := json.Unmarshal(raw, &cases); err != nil {
		fmt.Fprintln(os.Stderr, "dataset:", err)
		os.Exit(2)
	}

	fmt.Printf("%-14s %8s %10s %12s %10s\n", "provider", "pass", "p95 ms", "cost $", "fail")
	worst := 1.0
	for _, p := range strings.Split(*provs, ",") {
		var lats []float64
		var cost float64
		passed, failed := 0, 0
		for _, c := range cases {
			body, _ := json.Marshal(map[string]any{"model": p, "max_tokens": 200,
				"messages": []map[string]string{{"role": "user", "content": c.Prompt}}})
			req, _ := http.NewRequest("POST", *url+"/v1/chat/completions", bytes.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+*key)
			req.Header.Set("Content-Type", "application/json")
			t0 := time.Now()
			resp, err := http.DefaultClient.Do(req)
			lat := float64(time.Since(t0).Microseconds()) / 1000
			if err != nil {
				failed++
				continue
			}
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 {
				failed++
				continue
			}
			lats = append(lats, lat)
			cst, _ := strconv.ParseFloat(resp.Header.Get("X-RelayGuard-Cost-USD"), 64)
			cost += cst
			var out struct {
				Choices []struct {
					Message struct{ Content string } `json:"message"`
				} `json:"choices"`
			}
			_ = json.Unmarshal(b, &out)
			if len(out.Choices) > 0 && pass(c, out.Choices[0].Message.Content) {
				passed++
			}
		}
		sort.Float64s(lats)
		p95 := 0.0
		if len(lats) > 0 {
			i := int(float64(len(lats))*0.95+0.999999) - 1
			if i >= len(lats) {
				i = len(lats) - 1
			}
			p95 = lats[i]
		}
		rate := float64(passed) / float64(len(cases))
		if rate < worst {
			worst = rate
		}
		fmt.Printf("%-14s %7.0f%% %10.1f %12.6f %9.0f%%\n", p, rate*100, p95, cost, float64(failed)/float64(len(cases))*100)
	}
	if worst < *minPass {
		fmt.Fprintf(os.Stderr, "FAIL: lowest pass rate %.0f%% is below %.0f%%\n", worst*100, *minPass*100)
		os.Exit(1)
	}
}
