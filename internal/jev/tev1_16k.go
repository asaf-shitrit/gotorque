package jev

// Tev116k is Ollama's tev1 (ollama.com/library/tev1, 4B, Together AI) with its
// context raised to 16k, the local System One build that agreed best with Jev
// 1.14 among the Ollama decision models compared on 2026-12-08. The default
// tev1 tag sets num_ctx 2048, which refuses most hot functions, so the build
// is created from this Modelfile:
//
//	FROM tev1
//	PARAMETER num_ctx 16384
//
// with `ollama create tev1-16k -f Modelfile` (Ollama 0.40.21), and reached at
// GOTORQUE_JEV_BASE_URL=http://localhost:11434/v1.
const Tev116k = "tev1-16k"

// tev116kProfile was measured 2026-12-08 on an Apple M4 Pro with
// TestLiveBaseline, TestLiveReviewBaseline and TestLiveCanary (20 repeats, run
// twice; the runs differ by at most 0.0007). The cause and fix-kind baselines
// rest on 101 hot functions from gotorque discovery on development targets
// only (gojq and go-yaml 43, starlark 16, yq 14, gron 13, chroma and regexp2
// 8, tengo 4, scc 3), not on the 186-function benchmark the pinned build was
// measured on, which was not available. The review baseline rests on 9 gojq
// campaign patches, so treat it as rough.
//
// Two properties the pinned build's tests assert do not hold here, and are
// left asserted only for the pinned build: tev1 is deterministic, so every
// canary tolerance stays at the CanaryTolerance floor; and for skipped_effect
// (mean 0.31, sd 0.24) and off_target (mean 0.16, sd 0.21) a yes is not
// automatically unusual, so tev1 raises those two hazards only for p >= 0.79
// and p >= 0.59.
//
// Against Jev 1.14 on the same corpus, each z-scored against its own
// baseline: top cause agreed on 47%, mean Spearman 0.72, 91 cause flags
// against Jev's 82 (45% of Jev's caught), hazard flags agreed on 99%. A gojq
// campaign with these numbers passed the canary with no drift override and
// accepted 1 of 6 attempts (bufio in printValues, -3.7%).
var tev116kProfile = profile{
	causes: map[Cause]stats{
		CauseAlloc:        {mean: 0.5103, std: 0.3400},
		CauseUnbufferedIO: {mean: 0.0836, std: 0.1645},
		CauseStringBuild:  {mean: 0.1633, std: 0.1764},
		CauseFastPath:     {mean: 0.2841, std: 0.1726},
		CauseSuperlinear:  {mean: 0.1916, std: 0.1667},
		CausePrealloc:     {mean: 0.1537, std: 0.1588},
		CauseRedundant:    {mean: 0.3469, std: 0.1613},
	},
	kinds: map[FixKind]stats{
		KindBuilder:      {mean: 0.0707, std: 0.1580},
		KindDropFmt:      {mean: 0.1186, std: 0.2179},
		KindASCII:        {mean: 0.2180, std: 0.2783},
		KindCommonCase:   {mean: 0.6682, std: 0.1071},
		KindComputeOnce:  {mean: 0.2988, std: 0.1178},
		KindRemoveUnused: {mean: 0.3872, std: 0.1261},
		KindConversion:   {mean: 0.3772, std: 0.2222},
		KindStackScratch: {mean: 0.2694, std: 0.3022},
		KindSizeHint:     {mean: 0.3058, std: 0.2686},
	},
	review: map[Hazard]stats{
		HazardOutputOrder:    {mean: 0.0097, std: 0.0078},
		HazardErrorBehavior:  {mean: 0.0477, std: 0.0479},
		HazardDroppedError:   {mean: 0.1152, std: 0.1907},
		HazardSkippedEffect:  {mean: 0.3069, std: 0.2420},
		HazardBufferAliasing: {mean: 0.1880, std: 0.1084},
		HazardConcurrency:    {mean: 0.0101, std: 0.0054},
		HazardNumericOutput:  {mean: 0.0028, std: 0.0010},
		HazardOffTarget:      {mean: 0.1599, std: 0.2144},
	},
	canaryRecorded: map[string]float64{
		"alloc":         0.9360,
		"unbuffered_io": 0.8550,
		"string_build":  0.9138,
		"fast_path":     0.3711,
		"superlinear":   0.4494,
		"prealloc":      0.5897,
		"redundant":     0.3077,
	},
	canarySpread: map[string]float64{
		"alloc":         0.0002,
		"unbuffered_io": 0.0000,
		"string_build":  0.0000,
		"fast_path":     0.0000,
		"superlinear":   0.0000,
		"prealloc":      0.0029,
		"redundant":     0.0000,
	},
}
