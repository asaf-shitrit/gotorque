package jev

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestProfilesAreComplete holds every measured profile to the question sets:
// a missing or zero-spread entry would z-score to Inf or NaN.
func TestProfilesAreComplete(t *testing.T) {
	for model, p := range profiles {
		for _, c := range Causes {
			b, ok := p.causes[c]
			require.True(t, ok, "%s: no %s baseline", model, c)
			require.Positive(t, b.std, "%s: %s", model, c)
		}
		for _, k := range FixKinds {
			require.Positive(t, p.kinds[k].std, "%s: %s", model, k)
		}
		for _, h := range Hazards {
			require.Positive(t, p.review[h].std, "%s: %s", model, h)
		}
		for _, c := range canaryCauses {
			_, ok := p.canaryRecorded[string(c)]
			require.True(t, ok, "%s: no canary for %s", model, c)
			_, ok = p.canarySpread[string(c)]
			require.True(t, ok, "%s: no canary spread for %s", model, c)
		}
	}
}

func TestActiveProfileFollowsTheModel(t *testing.T) {
	t.Setenv(EnvJevModel, "")
	require.True(t, HasOwnBaselines())
	require.Equal(t, baseline[CauseFastPath], activeProfile().causes[CauseFastPath])

	t.Setenv(EnvJevModel, Tev116k+":latest")
	require.True(t, HasOwnBaselines())
	require.Equal(t, tev116kProfile.causes[CauseFastPath], activeProfile().causes[CauseFastPath])

	t.Setenv(EnvJevModel, "jev-1.14")
	require.False(t, HasOwnBaselines(), "an unmeasured build has no profile")
	require.Equal(t, baseline[CauseFastPath], activeProfile().causes[CauseFastPath], "it falls back to the pinned build's numbers")
}

// TestRankUsesTheActiveProfile checks that the same answer ranks differently
// under different builds' baselines: at fast_path 0.30 the pinned build is
// unusually sure (z ≈ 1.0) while tev1-16k answers that on most functions.
func TestRankUsesTheActiveProfile(t *testing.T) {
	answers := map[string]Answer{}
	for _, c := range Causes {
		answers[string(c)] = Answer{Type: "noul", Probability: 0.10}
	}
	answers[string(CauseFastPath)] = Answer{Type: "noul", Probability: 0.30}

	t.Setenv(EnvJevModel, "")
	pinned, err := Rank(answers)
	require.NoError(t, err)
	t.Setenv(EnvJevModel, Tev116k)
	local, err := Rank(answers)
	require.NoError(t, err)

	require.Equal(t, CauseFastPath, pinned[0].Cause)
	require.Greater(t, pinned[0].Z, 0.9)
	for _, s := range local {
		if s.Cause == CauseFastPath {
			require.Less(t, s.Z, 0.2)
		}
	}
}

func TestCanaryUsesTheActiveProfile(t *testing.T) {
	t.Setenv(EnvJevModel, Tev116k)
	answers := map[string]Answer{}
	for id, p := range tev116kProfile.canaryRecorded {
		answers[id] = Answer{Type: "noul", Probability: p}
	}
	require.Empty(t, canaryDrift(answers), "tev1-16k's own canary answers do not drift")

	t.Setenv(EnvJevModel, "")
	require.NotEmpty(t, canaryDrift(answers), "the same answers drift against the pinned build's canary")
}

func TestSameBuildIgnoresTheLatestTag(t *testing.T) {
	require.True(t, sameBuild("tev1-16k:latest", "tev1-16k"))
	require.True(t, sameBuild("tev1-16k", "tev1-16k:latest"))
	require.False(t, sameBuild("tev1:latest", "tev1-16k"))
}
