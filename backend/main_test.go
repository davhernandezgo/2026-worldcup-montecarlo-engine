package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
)

func ensureTestDataLoaded(t *testing.T) {
	t.Helper()
	if len(TeamsList) == 0 || len(TournamentGroups) == 0 {
		if err := loadDataFromDir("data"); err != nil {
			t.Fatalf("failed to load dataset: %v", err)
		}
	}
}

func TestComputeCrisisModifier(t *testing.T) {
	fullHealthy := []Player{
		{Name: "A", Quality: 90, Status: "active"},
		{Name: "B", Quality: 10, Status: "active"},
	}
	if got := computeCrisisModifier(fullHealthy); math.Abs(got-1.0) > 1e-9 {
		t.Fatalf("expected 1.0 for healthy roster, got %v", got)
	}

	injured := []Player{
		{Name: "A", Quality: 80, Status: "injured"},
		{Name: "B", Quality: 20, Status: "active"},
	}
	if got := computeCrisisModifier(injured); math.Abs(got-0.2) > 1e-9 {
		t.Fatalf("expected 0.2 for injured key player, got %v", got)
	}

	if got := computeCrisisModifier(nil); got != 1.0 {
		t.Fatalf("expected 1.0 for empty roster, got %v", got)
	}
}

func TestCalculateModifiers(t *testing.T) {
	req := SimulationRequest{
		EnvWeight:  1.0,
		IsAltitude: true,
		WBGT:       30.0,
		TravelA:    4000,
		TravelB:    500,
	}
	teamA := TeamStats{
		Confederation: "UEFA",
		IsAcclimated:  false,
		PlayStyle:     "high_press",
	}
	teamB := TeamStats{
		Confederation: "CONMEBOL",
		IsAcclimated:  true,
		PlayStyle:     "possession",
	}

	modA, modB := calculateModifiers(req, teamA, teamB)
	// teamA: 1.0 - 0.15 (altitude) - 0.10 (WBGT high_press) - 0.20 (travel) = 0.55
	if math.Abs(modA-0.55) > 1e-6 {
		t.Fatalf("expected modA ~0.55, got %v", modA)
	}
	// teamB: 1.0 + 0.05 (WBGT possession) = 1.05
	if math.Abs(modB-1.05) > 1e-6 {
		t.Fatalf("expected modB ~1.05, got %v", modB)
	}

	// Extreme travel distance must clamp cleanly at 0.1 instead of turning negative
	extremeReq := SimulationRequest{EnvWeight: 1.0, TravelA: 50000}
	clampedA, _ := calculateModifiers(extremeReq, teamA, teamB)
	if clampedA != 0.1 {
		t.Fatalf("expected clamped modifier 0.1, got %v", clampedA)
	}
}

func TestSimulateMatchWithSeed_DeterministicAndConservesIterations(t *testing.T) {
	req := SimulationRequest{
		OptaWeight:   0.35,
		EloWeight:    0.35,
		SocioWeight:  0.15,
		EnvWeight:    0.05,
		RandomWeight: 0.10,
	}
	strong := TeamStats{Name: "Strong", BaseElo: 2100, OptaRating: 92, SocioScore: 9.0, CrisisModifier: 1.0}
	weak := TeamStats{Name: "Weak", BaseElo: 1500, OptaRating: 60, SocioScore: 5.0, CrisisModifier: 1.0}

	// Prime number of iterations tests uneven worker distribution (1007 % 10 != 0)
	res1 := simulateMatchWithSeed(req, strong, weak, 1007, 42)
	res2 := simulateMatchWithSeed(req, strong, weak, 1007, 42)

	if res1 != res2 {
		t.Fatalf("expected identical seeded simulation responses, got %+v vs %+v", res1, res2)
	}

	probSum := res1.WinProbA + res1.WinProbB + res1.DrawProb
	if math.Abs(probSum-1.0) > 1e-9 {
		t.Fatalf("expected probabilities to sum to 1.0, got %v", probSum)
	}
	if res1.WinProbA <= res1.WinProbB {
		t.Fatalf("expected stronger team to win more often: A=%v B=%v", res1.WinProbA, res1.WinProbB)
	}
	if res1.Analysis == "" {
		t.Fatal("expected non-empty match analysis summary")
	}
}

func TestSimulateMatchZeroIterationsEdgeCase(t *testing.T) {
	team := TeamStats{Name: "Spain", BaseElo: 2000, OptaRating: 90, SocioScore: 8.5}
	res := simulateMatchWithSeed(SimulationRequest{}, team, team, 0, 1)
	if math.IsNaN(res.WinProbA) || math.IsNaN(res.ExpectedGoalA) {
		t.Fatalf("zero iterations produced NaN: %+v", res)
	}
}

func TestHTTPHandlersAndConcurrency(t *testing.T) {
	ensureTestDataLoaded(t)
	if len(TeamsList) < 2 {
		t.Fatalf("expected at least 2 teams loaded, got %d", len(TeamsList))
	}

	app := setupApp()

	// 1. Health endpoint
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if err != nil {
		t.Fatalf("health request failed: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/health, got %d", resp.StatusCode)
	}

	// 2. Concurrent /api/simulate, /api/teams, and /api/history requests under -race
	payload := SimulationRequest{
		TeamA:        TeamsList[0].Name,
		TeamB:        TeamsList[1].Name,
		OptaWeight:   0.3,
		EloWeight:    0.3,
		SocioWeight:  0.2,
		EnvWeight:    0.1,
		RandomWeight: 0.1,
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/api/simulate", bytes.NewReader(bodyBytes))
			req.Header.Set("Content-Type", "application/json")
			r, err := app.Test(req, -1)
			if err != nil {
				t.Errorf("worker %d /api/simulate error: %v", idx, err)
				return
			}
			if r.StatusCode != http.StatusOK {
				t.Errorf("worker %d status %d", idx, r.StatusCode)
			}

			histResp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/history", nil), -1)
			if err != nil {
				t.Errorf("worker %d /api/history error: %v", idx, err)
				return
			}
			if histResp.StatusCode != http.StatusOK {
				t.Errorf("worker %d /api/history status %d", idx, histResp.StatusCode)
			}
		}(i)
	}
	wg.Wait()

	// 3. Invalid team returns 400
	badReq := httptest.NewRequest(http.MethodPost, "/api/simulate", bytes.NewReader([]byte(`{"teamA":"UnknownFC","teamB":"NopeFC"}`)))
	badReq.Header.Set("Content-Type", "application/json")
	badResp, err := app.Test(badReq, -1)
	if err != nil {
		t.Fatalf("bad team request failed: %v", err)
	}
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown team, got %d", badResp.StatusCode)
	}
}

func TestSimulateTournamentAndBacktest(t *testing.T) {
	ensureTestDataLoaded(t)
	weights := SimulationRequest{
		OptaWeight:   0.3,
		EloWeight:    0.3,
		SocioWeight:  0.2,
		EnvWeight:    0.1,
		RandomWeight: 0.1,
	}

	trn := simulateTournament(weights)
	if len(trn.Groups) != 12 {
		t.Fatalf("expected 12 groups, got %d", len(trn.Groups))
	}
	if len(trn.Round32) != 16 || len(trn.Round16) != 8 || len(trn.Quarters) != 4 || len(trn.Semis) != 2 {
		t.Fatalf("unexpected knockout bracket counts: r32=%d r16=%d qf=%d sf=%d",
			len(trn.Round32), len(trn.Round16), len(trn.Quarters), len(trn.Semis))
	}
	if trn.Final.Winner == "" {
		t.Fatal("expected a tournament champion")
	}

	bt := simulateBacktest(weights, 4, 2)
	if bt.SimulationsRun != 4 {
		t.Fatalf("expected 4 simulations run, got %d", bt.SimulationsRun)
	}
	if bt.MostProbableTournament.Final.Winner == "" {
		t.Fatal("expected deterministic champion in most_probable_tournament")
	}
}

func BenchmarkSimulateMatchConcurrent(b *testing.B) {
	req := SimulationRequest{
		OptaWeight:   0.3,
		EloWeight:    0.3,
		SocioWeight:  0.2,
		EnvWeight:    0.1,
		RandomWeight: 0.1,
	}
	teamA := TeamStats{Name: "A", BaseElo: 1950, OptaRating: 88, SocioScore: 8.5, CrisisModifier: 1.0}
	teamB := TeamStats{Name: "B", BaseElo: 1890, OptaRating: 84, SocioScore: 8.0, CrisisModifier: 1.0}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = simulateMatchWithSeed(req, teamA, teamB, 10000, int64(i+1))
	}
}

func TestValidateSimulationRequest(t *testing.T) {
	valid := SimulationRequest{
		OptaWeight:   0.3,
		EloWeight:    0.3,
		SocioWeight:  0.2,
		EnvWeight:    0.1,
		RandomWeight: 0.1,
		WBGT:         24.5,
		TravelA:      1500,
		TravelB:      2000,
		Iterations:   5000,
	}
	if err := validateSimulationRequest(valid); err != nil {
		t.Fatalf("expected valid request, got %v", err)
	}

	cases := []struct {
		name string
		mod  func(*SimulationRequest)
	}{
		{"negative optaWeight", func(r *SimulationRequest) { r.OptaWeight = -0.1 }},
		{"NaN optaWeight", func(r *SimulationRequest) { r.OptaWeight = math.NaN() }},
		{"Inf eloWeight", func(r *SimulationRequest) { r.EloWeight = math.Inf(1) }},
		{"randomWeight > 1", func(r *SimulationRequest) { r.RandomWeight = 1.5 }},
		{"negative travel", func(r *SimulationRequest) { r.TravelA = -1 }},
		{"NaN travelB", func(r *SimulationRequest) { r.TravelB = math.NaN() }},
		{"wbgt too high", func(r *SimulationRequest) { r.WBGT = 75 }},
		{"NaN wbgt", func(r *SimulationRequest) { r.WBGT = math.NaN() }},
		{"iterations exceed max", func(r *SimulationRequest) { r.Iterations = maxMatchIterations + 1 }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := valid
			tc.mod(&req)
			if err := validateSimulationRequest(req); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestHTTPSeededDeterminismAndValidation(t *testing.T) {
	ensureTestDataLoaded(t)
	app := setupApp()

	seed := int64(20260611)
	reqPayload := SimulationRequest{
		TeamA:        TeamsList[0].Name,
		TeamB:        TeamsList[1].Name,
		OptaWeight:   0.35,
		EloWeight:    0.35,
		SocioWeight:  0.15,
		EnvWeight:    0.05,
		RandomWeight: 0.10,
		Iterations:   2000,
		Seed:         &seed,
	}
	raw, err := json.Marshal(reqPayload)
	if err != nil {
		t.Fatalf("marshal error: %v", err)
	}

	runOnce := func() SimulationResponse {
		req := httptest.NewRequest(http.MethodPost, "/api/simulate", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req, -1)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200, got %d", resp.StatusCode)
		}
		var out SimulationResponse
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode failed: %v", err)
		}
		return out
	}

	first := runOnce()
	second := runOnce()
	if first != second {
		t.Fatalf("seeded HTTP simulations diverged: %+v vs %+v", first, second)
	}
	if first.Iterations != 2000 || first.SeedUsed != seed {
		t.Fatalf("expected metadata iterations=2000 seed=%d, got %+v", seed, first)
	}

	// Negative weight returns 400
	badReq := httptest.NewRequest(http.MethodPost, "/api/simulate", bytes.NewReader([]byte(`{"teamA":"Spain","teamB":"Brazil","optaWeight":-1}`)))
	badReq.Header.Set("Content-Type", "application/json")
	badResp, err := app.Test(badReq, -1)
	if err != nil {
		t.Fatalf("bad weight request failed: %v", err)
	}
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for negative weight, got %d", badResp.StatusCode)
	}

	// Excessive backtest simulations returns 400
	badBt := httptest.NewRequest(http.MethodPost, "/api/backtest", bytes.NewReader([]byte(`{"simulations":9999}`)))
	badBt.Header.Set("Content-Type", "application/json")
	badBtResp, err := app.Test(badBt, -1)
	if err != nil {
		t.Fatalf("bad backtest request failed: %v", err)
	}
	if badBtResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for excessive simulations, got %d", badBtResp.StatusCode)
	}
}

func TestContextCancellation(t *testing.T) {
	ensureTestDataLoaded(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	weights := SimulationRequest{OptaWeight: 0.3, EloWeight: 0.3, SocioWeight: 0.2, EnvWeight: 0.1, RandomWeight: 0.1}
	_, err := simulateMatchWithContext(ctx, weights, TeamsList[0], TeamsList[1], 10000, 7)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled for match, got %v", err)
	}

	_, err = simulateBacktestWithContext(ctx, weights, 10, 4, 7)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled for backtest, got %v", err)
	}
}

func TestSimulateTournamentWithSeed_Deterministic(t *testing.T) {
	ensureTestDataLoaded(t)
	weights := SimulationRequest{OptaWeight: 0.3, EloWeight: 0.3, SocioWeight: 0.2, EnvWeight: 0.1, RandomWeight: 0.1}

	t1, err := simulateTournamentWithContext(context.Background(), weights, 998877)
	if err != nil {
		t.Fatalf("tournament 1 failed: %v", err)
	}
	t2, err := simulateTournamentWithContext(context.Background(), weights, 998877)
	if err != nil {
		t.Fatalf("tournament 2 failed: %v", err)
	}

	if !reflect.DeepEqual(t1, t2) {
		t.Fatalf("parallel group-stage tournament simulation is non-deterministic for identical seed")
	}
}

func TestExtendedMatchProbabilitiesAndParallelKnockoutParity(t *testing.T) {
	ensureTestDataLoaded(t)
	req := SimulationRequest{
		OptaWeight:   0.35,
		EloWeight:    0.35,
		SocioWeight:  0.15,
		EnvWeight:    0.05,
		RandomWeight: 0.10,
	}
	res := simulateMatchWithSeed(req, TeamsList[0], TeamsList[1], 3000, 12345)
	for name, p := range map[string]float64{
		"over25Prob":         res.Over25Prob,
		"bothTeamsScoreProb": res.BothTeamsScoreProb,
		"cleanSheetProbA":    res.CleanSheetProbA,
		"cleanSheetProbB":    res.CleanSheetProbB,
	} {
		if p < 0 || p > 1 || math.IsNaN(p) {
			t.Fatalf("probability %s out of range [0,1]: %v", name, p)
		}
	}

	// Verify parallel knockout matches are strictly deterministic across repeated runs for the same seed.
	teams := make([]string, 8)
	for i := 0; i < 8; i++ {
		teams[i] = TeamsList[i].Name
	}
	par1, conf1, err := simulatePhaseWithContext(context.Background(), teams, req, "Quarter-Finals", 777, true)
	if err != nil {
		t.Fatalf("parallel knockout phase 1 failed: %v", err)
	}
	par2, conf2, err := simulatePhaseWithContext(context.Background(), teams, req, "Quarter-Finals", 777, true)
	if err != nil {
		t.Fatalf("parallel knockout phase 2 failed: %v", err)
	}
	if !reflect.DeepEqual(par1, par2) || math.Abs(conf1-conf2) > 1e-9 {
		t.Fatalf("parallel knockout results were non-deterministic: run1=%+v run2=%+v", par1, par2)
	}
	if len(par1) != 4 {
		t.Fatalf("expected 4 Quarter-Final matches, got %d", len(par1))
	}
}

func TestSimulateTournamentUnknownTeamReturnsError(t *testing.T) {
	ensureTestDataLoaded(t)
	origGroups := TournamentGroups
	defer func() { TournamentGroups = origGroups }()

	TournamentGroups = []Group{
		{Group: "Z", Teams: []string{TeamsList[0].Name, "NonExistentFC"}},
	}
	weights := SimulationRequest{OptaWeight: 0.5, EloWeight: 0.5}
	_, err := simulateTournamentWithContext(context.Background(), weights, 42)
	if err == nil {
		t.Fatal("expected explicit error for unknown team in group instead of panic")
	}
}

func BenchmarkSimulateTournament(b *testing.B) {
	if len(TeamsList) == 0 || len(TournamentGroups) == 0 {
		if err := loadDataFromDir("data"); err != nil {
			b.Fatalf("failed to load dataset: %v", err)
		}
	}
	weights := SimulationRequest{OptaWeight: 0.3, EloWeight: 0.3, SocioWeight: 0.2, EnvWeight: 0.1, RandomWeight: 0.1}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := simulateTournamentWithContext(context.Background(), weights, int64(i+1))
		if err != nil {
			b.Fatalf("tournament error: %v", err)
		}
	}
}
