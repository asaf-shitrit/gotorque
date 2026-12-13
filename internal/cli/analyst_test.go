package cli

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/asaf-shitrit/gotorque/internal/agents"
	"github.com/asaf-shitrit/gotorque/internal/campaign"
	"github.com/asaf-shitrit/gotorque/internal/jev"
	"github.com/stretchr/testify/require"
)

func TestAttachJevUsesTheStubUnderADKStub(t *testing.T) {
	roles, config, err := configureOptimizeAgents(context.Background(), io.Discard, optimizeFlags{runADKStub: true})
	require.NoError(t, err)
	require.NotNil(t, config)
	require.Equal(t, jev.Stub{}, roles.Jev)
}

func TestAttachJevPreflightsTheGateway(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"answers":{"ok":{"type":"boolean","probability":1}}}`))
	}))
	defer srv.Close()
	t.Setenv(jev.EnvJevModel, "")
	t.Setenv(jev.EnvJevBaseURL, srv.URL)
	// This stub answers every question with the same fixed probability, so
	// Preflight's canary and release-date checks see drift against jev's
	// real recorded values; the override downgrades that to a warning, which
	// is all this test cares about proving (the gateway is reached and the
	// roles get wired up), not the drift guards themselves (covered in
	// internal/jev).
	t.Setenv(jev.EnvAllowDrift, "1")
	var out bytes.Buffer
	roles := &agents.Set{}
	require.NoError(t, attachJev(context.Background(), &out, roles, optimizeFlags{runADK: true}))
	require.IsType(t, jev.Client{}, roles.Jev)
	require.Contains(t, out.String(), "analyst, reviewer and explorer: Jev (tev1-16k)")
}

func TestAttachJevStopsOnAFailedPreflight(t *testing.T) {
	// Jev 1.13 is the opt-in build that needs an OpenRouter key.
	t.Setenv(jev.EnvJevModel, jev.Jev113)
	t.Setenv(jev.EnvJevBaseURL, "")
	t.Setenv(jev.EnvAPIKey, "")
	roles := &agents.Set{}
	err := attachJev(context.Background(), io.Discard, roles, optimizeFlags{runADK: true})
	require.ErrorContains(t, err, jev.EnvAPIKey)
	require.Nil(t, roles.Jev)
}

// A campaign that ran model roles cannot resume on this build, which has only
// Jev for them; a Jev campaign resumes, and so does one that never ran the
// graph (ADKMode empty).
func TestRequireJevCampaign(t *testing.T) {
	f := optimizeFlags{resume: "campaign-dir"}
	err := requireJevCampaign(campaign.State{ADKMode: "live", Analyst: ""}, f)
	require.ErrorContains(t, err, "ran model roles this build no longer has")
	require.ErrorContains(t, err, "campaign-dir")

	require.NoError(t, requireJevCampaign(campaign.State{ADKMode: "live", Analyst: campaign.AnalystJev}, f))
	require.NoError(t, requireJevCampaign(campaign.State{}, f))
}

// Each Jev build ranks against its own baselines, so a campaign resumes only
// on the build that started it; a campaign saved before the build was
// recorded ran Jev 1.13.
func TestRequireJevCampaignKeepsTheBuild(t *testing.T) {
	t.Setenv(jev.EnvJevModel, "")
	f := optimizeFlags{resume: "campaign-dir", runADK: true}
	jevState := campaign.State{ADKMode: "live", Analyst: campaign.AnalystJev}
	err := requireJevCampaign(jevState, f)
	require.ErrorContains(t, err, "ran Jev build "+jev.Jev113)
	require.ErrorContains(t, err, jev.EnvJevModel+"="+jev.Jev113)

	jevState.JevModel = jev.Tev116k
	require.NoError(t, requireJevCampaign(jevState, f))

	t.Setenv(jev.EnvJevModel, jev.Tev116k+":latest")
	require.NoError(t, requireJevCampaign(jevState, f))

	t.Setenv(jev.EnvJevModel, jev.Jev113)
	require.Error(t, requireJevCampaign(jevState, f))
	require.NoError(t, requireJevCampaign(jevState, optimizeFlags{resume: "campaign-dir", runADKStub: true}))
}
