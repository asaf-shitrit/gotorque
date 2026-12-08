package jev

import "strings"

// profile is everything gotorque measured about one Jev-compatible build: the
// cause, fix-kind and review baselines that z-score its answers, the canary
// its preflight compares against, and the provider its answers must come
// through ("" when any provider is accepted). Scores are only comparable to
// the baseline they were measured with, so a build is ranked against its own
// profile, never another build's.
type profile struct {
	causes         map[Cause]stats
	kinds          map[FixKind]stats
	review         map[Hazard]stats
	canaryRecorded map[string]float64
	canarySpread   map[string]float64
	provider       string
}

// profiles holds every measured build, keyed by the id GOTORQUE_JEV_MODEL
// names. The pinned build is the default; any other entry exists because its
// numbers were measured with TestLiveBaseline, TestLiveReviewBaseline and
// TestLiveCanary against the same questions (the digests are shared, since
// they cover question text and state, not answers).
var profiles = map[string]profile{
	Model:   {causes: baseline, kinds: kindBaseline, review: reviewBaseline, canaryRecorded: canaryRecorded, canarySpread: canarySpread, provider: pinnedProvider},
	Tev116k: tev116kProfile,
}

// activeProfile is the active build's profile. A build with none (an
// unmeasured GOTORQUE_JEV_MODEL) is scored against the pinned build's numbers,
// as before profiles existed: its canary will likely drift and its rankings
// are approximate (see HasOwnBaselines).
func activeProfile() profile {
	if p, ok := profiles[profileKey(ActiveModel())]; ok {
		return p
	}
	return profiles[Model]
}

// HasOwnBaselines reports whether the active build is scored against numbers
// measured on it, rather than borrowed from the pinned build.
func HasOwnBaselines() bool {
	_, ok := profiles[profileKey(ActiveModel())]
	return ok
}

// profileKey drops Ollama's default ":latest" tag, so "tev1-16k" and
// "tev1-16k:latest" name the same build.
func profileKey(model string) string {
	return strings.TrimSuffix(model, ":latest")
}
