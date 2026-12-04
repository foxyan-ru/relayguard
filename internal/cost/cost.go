// Package cost turns token counts into estimated dollars.
// Prices come from config and are ESTIMATES: label them as such in any report.
package cost

type Price struct {
	InPer1K  float64 `json:"input_per_1k"`
	OutPer1K float64 `json:"output_per_1k"`
}

func Estimate(p Price, inTokens, outTokens int) float64 {
	return float64(inTokens)/1000*p.InPer1K + float64(outTokens)/1000*p.OutPer1K
}
