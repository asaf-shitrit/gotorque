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

// tev116kProfile was measured 2026-12-08 on an Apple M4 Pro. The cause and
// fix-kind baselines come from TestLiveBaseline over the 170 functions of
// scripts/jevbench (85 single-function performance fixes, before and after),
// and the review baseline from TestLiveReviewBaseline over its 85 patches, the
// same shape of corpus the pinned build was measured on (ADR 0012). The canary
// is TestLiveCanary at 20 repeats, run twice; the runs differ by at most
// 0.0007.
//
// Two properties the pinned build's tests assert do not hold here, and are
// left asserted only for the pinned build: tev1 is deterministic, so every
// canary tolerance stays at the CanaryTolerance floor; and for skipped_effect,
// off_target and buffer_aliasing a yes is not automatically unusual, so tev1
// raises those three hazards only for p >= 0.87, 0.63 and 0.52.
//
// On jevbench (scripts/jevbench/score.py), against Jev 1.14 on the same
// corpus: the labelled cause scores higher before the fix than after on 65% of
// fixes (Jev 1.14: 75%), drops by at least 0.1 on 33% (40%), and ranks first
// on 34% (31%); 13% of the real patches raise a hazard (18%). Jev 1.13 scored
// 88%, 59%, 51% and 14% on ADR 0012's corpus, which was not kept, so those are
// not a like-for-like comparison. A fully local gojq campaign on an earlier
// profile (101 hot functions from development targets, 9 gojq patches) passed
// the canary with no drift override and accepted 1 of 6 attempts (bufio in
// printValues, -3.7%).
var tev116kProfile = profile{
	causes: map[Cause]stats{
		CauseAlloc:        {mean: 0.6356, std: 0.3044},
		CauseUnbufferedIO: {mean: 0.0760, std: 0.1560},
		CauseStringBuild:  {mean: 0.2276, std: 0.2384},
		CauseFastPath:     {mean: 0.2867, std: 0.1671},
		CauseSuperlinear:  {mean: 0.1932, std: 0.1744},
		CausePrealloc:     {mean: 0.2270, std: 0.2087},
		CauseRedundant:    {mean: 0.4304, std: 0.1705},
	},
	kinds: map[FixKind]stats{
		KindBuilder:      {mean: 0.2254, std: 0.2683},
		KindDropFmt:      {mean: 0.0926, std: 0.2005},
		KindASCII:        {mean: 0.2969, std: 0.3187},
		KindCommonCase:   {mean: 0.7102, std: 0.1229},
		KindComputeOnce:  {mean: 0.3658, std: 0.1460},
		KindRemoveUnused: {mean: 0.4433, std: 0.1018},
		KindConversion:   {mean: 0.4566, std: 0.1950},
		KindStackScratch: {mean: 0.4956, std: 0.3380},
		KindSizeHint:     {mean: 0.4580, std: 0.2825},
	},
	review: map[Hazard]stats{
		HazardOutputOrder:    {mean: 0.0392, std: 0.0794},
		HazardErrorBehavior:  {mean: 0.0601, std: 0.1268},
		HazardDroppedError:   {mean: 0.0449, std: 0.0952},
		HazardSkippedEffect:  {mean: 0.3727, std: 0.2448},
		HazardBufferAliasing: {mean: 0.2483, std: 0.1321},
		HazardConcurrency:    {mean: 0.0420, std: 0.1235},
		HazardNumericOutput:  {mean: 0.0241, std: 0.0442},
		HazardOffTarget:      {mean: 0.2956, std: 0.1640},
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
