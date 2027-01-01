package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/cors"
)

const (
	defaultMatchIterations = 10000
	maxMatchIterations     = 250000
	defaultBacktestSims    = 100
	maxBacktestSims        = 500
)

type SimulationRequest struct {
	TeamA        string  `json:"teamA"`
	TeamB        string  `json:"teamB"`
	OptaWeight   float64 `json:"optaWeight"`
	EloWeight    float64 `json:"eloWeight"`
	SocioWeight  float64 `json:"socioWeight"`
	EnvWeight    float64 `json:"envWeight"`
	RandomWeight float64 `json:"randomWeight"`
	IsAltitude   bool    `json:"isAltitude"`
	WBGT         float64 `json:"wbgt"`
	TravelA      float64 `json:"travelA"`
	TravelB      float64 `json:"travelB"`
	Iterations   int     `json:"iterations,omitempty"`
	Seed         *int64  `json:"seed,omitempty"`
}

type SimulationResponse struct {
	WinProbA           float64    `json:"winProbA"`
	WinProbB           float64    `json:"winProbB"`
	DrawProb           float64    `json:"drawProb"`
	WinProbACI         [2]float64 `json:"winProbACI"`
	WinProbBCI         [2]float64 `json:"winProbBCI"`
	DrawProbCI         [2]float64 `json:"drawProbCI"`
	OutcomeEntropy     float64    `json:"outcomeEntropy"`
	ExpectedGoalA      float64    `json:"expectedGoalA"`
	ExpectedGoalB      float64    `json:"expectedGoalB"`
	Over25Prob         float64    `json:"over25Prob"`
	BothTeamsScoreProb float64    `json:"bothTeamsScoreProb"`
	CleanSheetProbA    float64    `json:"cleanSheetProbA"`
	CleanSheetProbB    float64    `json:"cleanSheetProbB"`
	Analysis           string     `json:"analysis"`
	Iterations         int        `json:"iterations,omitempty"`
	SeedUsed           int64      `json:"seedUsed,omitempty"`
}

type Player struct {
	Name    string  `json:"name"`
	Quality float64 `json:"quality"`
	Status  string  `json:"status"`
}

type TeamStats struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Confederation  string   `json:"confederation"`
	BaseElo        float64  `json:"baseElo"`
	OptaRating     float64  `json:"optaRating"`
	SocioScore     float64  `json:"socioScore"`
	IsAcclimated   bool     `json:"isAcclimated"`
	PlayStyle      string   `json:"playStyle"`
	Roster         []Player `json:"roster"`
	CrisisModifier float64  `json:"-"`
}

var TeamsDB = make(map[string]TeamStats)
var TeamsList = []TeamStats{}

type Group struct {
	Group string   `json:"group"`
	Teams []string `json:"teams"`
}

var TournamentGroups []Group

// TournamentRequest wraps base weights for full-tournament and backtest runs.
type TournamentRequest struct {
	Weights     SimulationRequest `json:"weights"`
	Simulations int               `json:"simulations,omitempty"`
	Seed        *int64            `json:"seed,omitempty"`
}

type GroupStanding struct {
	TeamName string
	Points   int
	GD       float64
	GF       float64
}

type MatchNode struct {
	Phase  string  `json:"phase"`
	TeamA  string  `json:"teamA"`
	TeamB  string  `json:"teamB"`
	ScoreA float64 `json:"scoreA"`
	ScoreB float64 `json:"scoreB"`
	Winner string  `json:"winner"`
}

type TournamentResponse struct {
	Groups           map[string][]GroupStanding `json:"groups"`
	Round32          []MatchNode                `json:"round32"`
	Round16          []MatchNode                `json:"round16"`
	Quarters         []MatchNode                `json:"quarters"`
	Semis            []MatchNode                `json:"semis"`
	Final            MatchNode                  `json:"final"`
	GlobalConfidence float64                    `json:"globalConfidence"`
}

type BacktestResponse struct {
	SimulationsRun         int                `json:"simulations_run"`
	ChampionCounts         map[string]int     `json:"champion_counts"`
	AverageSurpriseFactor  float64            `json:"average_surprise_factor"`
	ExecutionTimeMs        int64              `json:"execution_time_ms"`
	MostProbableTournament TournamentResponse `json:"most_probable_tournament"`
}

type SimulationLog struct {
	ID         string    `json:"id"`
	Timestamp  time.Time `json:"timestamp"`
	Type       string    `json:"type"`
	Confidence float64   `json:"confidence"`
}

var HistoryLog = make([]SimulationLog, 0)
var historyMutex sync.Mutex

func addLog(logItem SimulationLog) {
	historyMutex.Lock()
	defer historyMutex.Unlock()
	HistoryLog = append([]SimulationLog{logItem}, HistoryLog...)
	if len(HistoryLog) > 10 {
		HistoryLog = HistoryLog[:10]
	}
}

func computeCrisisModifier(roster []Player) float64 {
	var activeQuality, totalQuality float64
	for _, player := range roster {
		totalQuality += player.Quality
		if player.Status == "active" {
			activeQuality += player.Quality
		}
	}
	if totalQuality > 0 {
		return activeQuality / totalQuality
	}
	return 1.0
}

func loadDataFromDir(dataDir string) error {
	teamsPath := filepath.Join(dataDir, "teams_data.json")
	file, err := os.ReadFile(teamsPath)
	if err != nil {
		return fmt.Errorf("reading teams_data.json: %w", err)
	}

	var loadedTeams []TeamStats
	if err := json.Unmarshal(file, &loadedTeams); err != nil {
		return fmt.Errorf("parsing teams_data.json: %w", err)
	}

	newDB := make(map[string]TeamStats, len(loadedTeams))
	for i := range loadedTeams {
		loadedTeams[i].CrisisModifier = computeCrisisModifier(loadedTeams[i].Roster)
		newDB[loadedTeams[i].Name] = loadedTeams[i]
	}

	TeamsList = loadedTeams
	TeamsDB = newDB

	groupsPath := filepath.Join(dataDir, "tournament_structure.json")
	fileGroups, err := os.ReadFile(groupsPath)
	if err == nil {
		var loadedGroups []Group
		if err := json.Unmarshal(fileGroups, &loadedGroups); err == nil {
			TournamentGroups = loadedGroups
		}
	}
	return nil
}

func loadData() {
	if err := loadDataFromDir("data"); err != nil {
		log.Fatalf("Error loading dataset: %v", err)
	}
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func validateSimulationRequest(req SimulationRequest) error {
	weights := []float64{req.OptaWeight, req.EloWeight, req.SocioWeight, req.EnvWeight, req.RandomWeight}
	for _, w := range weights {
		if !isFinite(w) || w < 0 {
			return errors.New("simulation weights must be finite and non-negative")
		}
	}
	if req.RandomWeight > 1.0 {
		return errors.New("randomWeight must be <= 1.0")
	}
	if !isFinite(req.TravelA) || !isFinite(req.TravelB) || req.TravelA < 0 || req.TravelB < 0 {
		return errors.New("travel distances must be finite and non-negative")
	}
	if !isFinite(req.WBGT) || req.WBGT < -30 || req.WBGT > 60 {
		return errors.New("wbgt must be finite and between -30 and 60 Celsius")
	}
	if req.Iterations < 0 || req.Iterations > maxMatchIterations {
		return fmt.Errorf("iterations must be between 1 and %d", maxMatchIterations)
	}
	return nil
}

func setupApp() *fiber.App {
	app := fiber.New()
	app.Use(cors.New())

	app.Get("/api/health", func(c *fiber.Ctx) error {
		return c.JSON(fiber.Map{
			"status":       "ok",
			"teamsLoaded":  len(TeamsList),
			"groupsLoaded": len(TournamentGroups),
		})
	})

	app.Get("/api/teams", func(c *fiber.Ctx) error {
		return c.JSON(TeamsList)
	})

	app.Get("/api/history", func(c *fiber.Ctx) error {
		historyMutex.Lock()
		snapshot := make([]SimulationLog, len(HistoryLog))
		copy(snapshot, HistoryLog)
		historyMutex.Unlock()
		return c.JSON(snapshot)
	})

	app.Post("/api/simulate", func(c *fiber.Ctx) error {
		req := new(SimulationRequest)
		if err := c.BodyParser(req); err != nil {
			return c.Status(400).JSON(fiber.Map{"error": "Invalid request"})
		}
		if err := validateSimulationRequest(*req); err != nil {
			return c.Status(400).JSON(fiber.Map{"error": err.Error()})
		}
		if req.TeamA == req.TeamB && req.TeamA != "" {
			return c.Status(400).JSON(fiber.Map{"error": "teamA and teamB must be different teams"})
		}

		teamA, okA := TeamsDB[req.TeamA]
		teamB, okB := TeamsDB[req.TeamB]
		if !okA || !okB {
			return c.Status(400).JSON(fiber.Map{"error": "Team not found"})
		}

		iterations := req.Iterations
		if iterations == 0 {
			iterations = defaultMatchIterations
		}
		seed := time.Now().UnixNano()
		if req.Seed != nil {
			seed = *req.Seed
		}

		res, err := simulateMatchWithContext(c.UserContext(), *req, teamA, teamB, iterations, seed)
		if err != nil {
			return c.Status(fiber.StatusRequestTimeout).JSON(fiber.Map{"error": "Simulation cancelled"})
		}
		return c.JSON(res)
	})

	app.Post("/api/tournament", func(c *fiber.Ctx) error {
		req := new(TournamentRequest)
		if err := c.BodyParser(req); err != nil {
			return c.Status(400).JSON(fiber.Map{"error": "Invalid request"})
		}
		if err := validateSimulationRequest(req.Weights); err != nil {
			return c.Status(400).JSON(fiber.Map{"error": err.Error()})
		}

		seed := time.Now().UnixNano()
		if req.Seed != nil {
			seed = *req.Seed
		}
		res, err := simulateTournamentWithContext(c.UserContext(), req.Weights, seed)
		if err != nil {
			return c.Status(fiber.StatusRequestTimeout).JSON(fiber.Map{"error": "Tournament simulation cancelled"})
		}
		return c.JSON(res)
	})

	app.Post("/api/backtest", func(c *fiber.Ctx) error {
		req := new(TournamentRequest)
		if err := c.BodyParser(req); err != nil {
			return c.Status(400).JSON(fiber.Map{"error": "Invalid request"})
		}
		if err := validateSimulationRequest(req.Weights); err != nil {
			return c.Status(400).JSON(fiber.Map{"error": err.Error()})
		}
		if req.Simulations < 0 || req.Simulations > maxBacktestSims {
			return c.Status(400).JSON(fiber.Map{"error": fmt.Sprintf("simulations must be between 1 and %d", maxBacktestSims)})
		}
		totalSims := req.Simulations
		if totalSims == 0 {
			totalSims = defaultBacktestSims
		}
		seed := time.Now().UnixNano()
		if req.Seed != nil {
			seed = *req.Seed
		}

		res, err := simulateBacktestWithContext(c.UserContext(), req.Weights, totalSims, 20, seed)
		if err != nil {
			return c.Status(fiber.StatusRequestTimeout).JSON(fiber.Map{"error": "Backtest cancelled"})
		}
		return c.JSON(res)
	})

	return app
}

func main() {
	loadData()
	app := setupApp()
	log.Fatal(app.Listen(":8080"))
}

type matchWorkerTotals struct {
	winsA       int
	winsB       int
	draws       int
	over25      int
	btts        int
	cleanSheetA int
	cleanSheetB int
	totalGA     float64
	totalGB     float64
}

func effectiveCrisisModifier(t TeamStats) float64 {
	if t.CrisisModifier <= 0 {
		return 1.0
	}
	return t.CrisisModifier
}

func clampModifier(v float64) float64 {
	if v < 0.1 {
		return 0.1
	}
	if v > 2.0 {
		return 2.0
	}
	return v
}

func buildMatchAnalysis(req SimulationRequest, teamA, teamB TeamStats, modA, modB, winProbA, winProbB, drawProb float64) string {
	var factors []string
	if winProbA > winProbB && winProbA >= drawProb {
		factors = append(factors, fmt.Sprintf("%s lidera la proyección (%.1f%% victoria)", teamA.Name, winProbA*100))
	} else if winProbB > winProbA && winProbB >= drawProb {
		factors = append(factors, fmt.Sprintf("%s lidera la proyección (%.1f%% victoria)", teamB.Name, winProbB*100))
	} else {
		factors = append(factors, fmt.Sprintf("Duelo equilibrado (%.1f%% probabilidad de empate)", drawProb*100))
	}

	if req.IsAltitude {
		factors = append(factors, "altitud activa")
	}
	if req.WBGT > 26 {
		factors = append(factors, fmt.Sprintf("estrés térmico WBGT %.1f°C", req.WBGT))
	}
	if req.TravelA > 2000 || req.TravelB > 2000 {
		factors = append(factors, fmt.Sprintf("fatiga logística (mod %.2fx vs %.2fx)", modA, modB))
	}
	if effectiveCrisisModifier(teamA) < 0.95 || effectiveCrisisModifier(teamB) < 0.95 {
		factors = append(factors, fmt.Sprintf("salud de plantel %.0f%% vs %.0f%%", effectiveCrisisModifier(teamA)*100, effectiveCrisisModifier(teamB)*100))
	}

	return strings.Join(factors, " · ") + "."
}

func simulateMatchConcurrent(req SimulationRequest, teamA, teamB TeamStats, iterations int) SimulationResponse {
	return simulateMatchWithSeed(req, teamA, teamB, iterations, time.Now().UnixNano())
}

func simulateMatchWithSeed(req SimulationRequest, teamA, teamB TeamStats, iterations int, baseSeed int64) SimulationResponse {
	res, _ := simulateMatchWithContext(context.Background(), req, teamA, teamB, iterations, baseSeed)
	return res
}

func wilsonInterval95(successes, n int) [2]float64 {
	if n <= 0 {
		return [2]float64{0, 0}
	}
	const z = 1.959963984540054 // 95% two-sided normal quantile
	nf := float64(n)
	p := float64(successes) / nf
	z2 := z * z
	denom := 1.0 + z2/nf
	center := (p + z2/(2.0*nf)) / denom
	halfWidth := (z / denom) * math.Sqrt((p*(1.0-p))/nf+z2/(4.0*nf*nf))
	return [2]float64{math.Max(0.0, center-halfWidth), math.Min(1.0, center+halfWidth)}
}

func outcomeEntropy(probs ...float64) float64 {
	if len(probs) <= 1 {
		return 0.0
	}
	var h float64
	for _, p := range probs {
		if p > 0 {
			h -= p * math.Log2(p)
		}
	}
	maxH := math.Log2(float64(len(probs)))
	if maxH <= 0 {
		return 0.0
	}
	return math.Min(1.0, math.Max(0.0, h/maxH))
}

func runMatchWorker(ctx context.Context, req SimulationRequest, baseScoreA, baseScoreB float64, workerIters int, baseSeed int64, workerIdx int) matchWorkerTotals {
	// Distinct non-zero stride per worker prevents identical PCG streams across concurrent goroutines.
	seed1 := uint64(baseSeed) ^ (uint64(workerIdx+1) * 0x9e3779b97f4a7c15)
	seed2 := uint64(workerIdx+1)*0xbf58476d1ce4e5b9 + 1
	localRand := rand.New(rand.NewPCG(seed1, seed2))
	var local matchWorkerTotals

	for i := 0; i < workerIters; i++ {
		if i&255 == 0 && ctx.Err() != nil {
			return local
		}

		rngA := 1.0 + (localRand.Float64()*2-1)*req.RandomWeight
		rngB := 1.0 + (localRand.Float64()*2-1)*req.RandomWeight

		finalA, finalB := baseScoreA*rngA, baseScoreB*rngB

		noise := 0.0
		if req.RandomWeight > 0 {
			noise = localRand.NormFloat64() * 0.8
		}
		gA := math.Max(0, (finalA-finalB)/500.0+1.1+noise)
		gB := math.Max(0, (finalB-finalA)/500.0+1.1+noise)

		local.totalGA += gA
		local.totalGB += gB

		goalsA := int(gA)
		goalsB := int(gB)
		if goalsA+goalsB >= 3 {
			local.over25++
		}
		if goalsA > 0 && goalsB > 0 {
			local.btts++
		}
		if goalsB == 0 {
			local.cleanSheetA++
		}
		if goalsA == 0 {
			local.cleanSheetB++
		}

		if goalsA > goalsB {
			local.winsA++
		} else if goalsB > goalsA {
			local.winsB++
		} else {
			local.draws++
		}
	}

	return local
}

func simulateMatchWithContext(ctx context.Context, req SimulationRequest, teamA, teamB TeamStats, iterations int, baseSeed int64) (SimulationResponse, error) {
	return simulateMatchExecution(ctx, req, teamA, teamB, iterations, baseSeed, true)
}

func simulateMatchExecution(ctx context.Context, req SimulationRequest, teamA, teamB TeamStats, iterations int, baseSeed int64, parallel bool) (SimulationResponse, error) {
	if err := ctx.Err(); err != nil {
		return SimulationResponse{}, err
	}

	modA, modB := calculateModifiers(req, teamA, teamB)
	if iterations <= 0 {
		return SimulationResponse{
			Analysis: buildMatchAnalysis(req, teamA, teamB, modA, modB, 0, 0, 0),
			SeedUsed: baseSeed,
		}, nil
	}

	crisisA := effectiveCrisisModifier(teamA)
	crisisB := effectiveCrisisModifier(teamB)
	baseScoreA := ((teamA.BaseElo * req.EloWeight) + (teamA.OptaRating * 10 * req.OptaWeight) + (teamA.SocioScore * 100 * req.SocioWeight)) * modA * crisisA
	baseScoreB := ((teamB.BaseElo * req.EloWeight) + (teamB.OptaRating * 10 * req.OptaWeight) + (teamB.SocioScore * 100 * req.SocioWeight)) * modB * crisisB

	var winsA, winsB, draws, over25, btts, cleanSheetA, cleanSheetB int
	var totalGA, totalGB float64

	if !parallel || iterations < 256 {
		local := runMatchWorker(ctx, req, baseScoreA, baseScoreB, iterations, baseSeed, 0)
		if err := ctx.Err(); err != nil {
			return SimulationResponse{}, err
		}
		winsA, winsB, draws = local.winsA, local.winsB, local.draws
		over25, btts = local.over25, local.btts
		cleanSheetA, cleanSheetB = local.cleanSheetA, local.cleanSheetB
		totalGA, totalGB = local.totalGA, local.totalGB
	} else {
		numWorkers := 10
		if iterations < numWorkers {
			numWorkers = iterations
		}

		baseIters := iterations / numWorkers
		rem := iterations % numWorkers

		workerResults := make([]matchWorkerTotals, numWorkers)
		var wg sync.WaitGroup

		for w := 0; w < numWorkers; w++ {
			iters := baseIters
			if w < rem {
				iters++
			}
			wg.Add(1)
			go func(workerIdx, workerIters int) {
				defer wg.Done()
				workerResults[workerIdx] = runMatchWorker(ctx, req, baseScoreA, baseScoreB, workerIters, baseSeed, workerIdx)
			}(w, iters)
		}

		wg.Wait()
		if err := ctx.Err(); err != nil {
			return SimulationResponse{}, err
		}

		for _, wr := range workerResults {
			winsA += wr.winsA
			winsB += wr.winsB
			draws += wr.draws
			over25 += wr.over25
			btts += wr.btts
			cleanSheetA += wr.cleanSheetA
			cleanSheetB += wr.cleanSheetB
			totalGA += wr.totalGA
			totalGB += wr.totalGB
		}
	}

	n := float64(iterations)
	winProbA := float64(winsA) / n
	winProbB := float64(winsB) / n
	drawProb := float64(draws) / n

	return SimulationResponse{
		WinProbA:           winProbA,
		WinProbB:           winProbB,
		DrawProb:           drawProb,
		WinProbACI:         wilsonInterval95(winsA, iterations),
		WinProbBCI:         wilsonInterval95(winsB, iterations),
		DrawProbCI:         wilsonInterval95(draws, iterations),
		OutcomeEntropy:     outcomeEntropy(winProbA, winProbB, drawProb),
		ExpectedGoalA:      totalGA / n,
		ExpectedGoalB:      totalGB / n,
		Over25Prob:         float64(over25) / n,
		BothTeamsScoreProb: float64(btts) / n,
		CleanSheetProbA:    float64(cleanSheetA) / n,
		CleanSheetProbB:    float64(cleanSheetB) / n,
		Analysis:           buildMatchAnalysis(req, teamA, teamB, modA, modB, winProbA, winProbB, drawProb),
		Iterations:         iterations,
		SeedUsed:           baseSeed,
	}, nil
}

func calculateModifiers(req SimulationRequest, teamA, teamB TeamStats) (float64, float64) {
	modA, modB := 1.0, 1.0
	if req.IsAltitude {
		if !teamA.IsAcclimated && teamA.Confederation == "UEFA" {
			modA -= 0.15 * req.EnvWeight
		}
		if !teamB.IsAcclimated && teamB.Confederation == "UEFA" {
			modB -= 0.15 * req.EnvWeight
		}
	}
	if req.WBGT > 26 {
		if teamA.PlayStyle == "high_press" {
			modA -= 0.10 * req.EnvWeight
		}
		if teamB.PlayStyle == "high_press" {
			modB -= 0.10 * req.EnvWeight
		}
		if teamA.PlayStyle == "possession" {
			modA += 0.05 * req.EnvWeight
		}
		if teamB.PlayStyle == "possession" {
			modB += 0.05 * req.EnvWeight
		}
	}
	if req.TravelA > 2000 {
		modA -= (req.TravelA - 2000) / 10000.0 * req.EnvWeight
	}
	if req.TravelB > 2000 {
		modB -= (req.TravelB - 2000) / 10000.0 * req.EnvWeight
	}
	return clampModifier(modA), clampModifier(modB)
}

func simulateBacktest(weights SimulationRequest, totalSims, numWorkers int) BacktestResponse {
	res, _ := simulateBacktestWithContext(context.Background(), weights, totalSims, numWorkers, time.Now().UnixNano())
	return res
}

func simulateBacktestWithContext(ctx context.Context, weights SimulationRequest, totalSims, numWorkers int, baseSeed int64) (BacktestResponse, error) {
	if err := ctx.Err(); err != nil {
		return BacktestResponse{}, err
	}
	if totalSims <= 0 {
		totalSims = 1
	}
	if numWorkers <= 0 {
		numWorkers = 1
	}
	if totalSims < numWorkers {
		numWorkers = totalSims
	}

	start := time.Now()
	championCounts := make(map[string]int)
	var totalConfidence float64
	var mu sync.Mutex
	var wg sync.WaitGroup

	jobs := make(chan int, totalSims)
	for w := 0; w < numWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for simIdx := range jobs {
				if ctx.Err() != nil {
					return
				}
				simSeed := baseSeed + int64(simIdx+1)*7919
				res, err := simulateTournamentInternal(ctx, weights, simSeed, false, false)
				if err != nil {
					return
				}
				mu.Lock()
				championCounts[res.Final.Winner]++
				totalConfidence += res.GlobalConfidence
				mu.Unlock()
			}
		}()
	}

	for i := 0; i < totalSims; i++ {
		jobs <- i
	}
	close(jobs)
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return BacktestResponse{}, err
	}

	deterministicWeights := weights
	deterministicWeights.RandomWeight = 0.0
	mostProbable, err := simulateTournamentInternal(ctx, deterministicWeights, baseSeed, false, false)
	if err != nil {
		return BacktestResponse{}, err
	}

	execTime := time.Since(start).Milliseconds()
	avgConf := totalConfidence / float64(totalSims)
	avgSurprise := 1.0 - avgConf

	addLog(SimulationLog{
		ID:         fmt.Sprintf("BKT-%d", time.Now().UnixNano()),
		Timestamp:  time.Now(),
		Type:       fmt.Sprintf("Backtest (%dx)", totalSims),
		Confidence: avgConf,
	})

	return BacktestResponse{
		SimulationsRun:         totalSims,
		ChampionCounts:         championCounts,
		AverageSurpriseFactor:  avgSurprise,
		ExecutionTimeMs:        execTime,
		MostProbableTournament: mostProbable,
	}, nil
}

func sortStandings(list []GroupStanding) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].Points == list[j].Points {
			if list[i].GD == list[j].GD {
				if list[i].GF == list[j].GF {
					return list[i].TeamName < list[j].TeamName
				}
				return list[i].GF > list[j].GF
			}
			return list[i].GD > list[j].GD
		}
		return list[i].Points > list[j].Points
	})
}

// simulateTournament runs the 48-team 2026 FIFA World Cup format (12 groups + 32-team bracket).
func simulateTournament(weights SimulationRequest) TournamentResponse {
	res, _ := simulateTournamentWithContext(context.Background(), weights, time.Now().UnixNano())
	return res
}

func simulateTournamentWithContext(ctx context.Context, weights SimulationRequest, baseSeed int64) (TournamentResponse, error) {
	return simulateTournamentInternal(ctx, weights, baseSeed, true, true)
}

func simulateTournamentInternal(ctx context.Context, weights SimulationRequest, baseSeed int64, parallelStages bool, recordLog bool) (TournamentResponse, error) {
	if err := ctx.Err(); err != nil {
		return TournamentResponse{}, err
	}

	groupSlices := make([][]GroupStanding, len(TournamentGroups))
	var groupErr error
	var groupErrMu sync.Mutex
	setGroupErr := func(err error) {
		if err == nil {
			return
		}
		groupErrMu.Lock()
		if groupErr == nil {
			groupErr = err
		}
		groupErrMu.Unlock()
	}

	computeGroup := func(idx int, grp Group) {
		standings := make(map[string]*GroupStanding, len(grp.Teams))
		for _, t := range grp.Teams {
			standings[t] = &GroupStanding{TeamName: t}
		}

		for i := 0; i < len(grp.Teams); i++ {
			for j := i + 1; j < len(grp.Teams); j++ {
				if ctx.Err() != nil {
					return
				}
				nameA, nameB := grp.Teams[i], grp.Teams[j]
				tA, okA := TeamsDB[nameA]
				if !okA {
					setGroupErr(fmt.Errorf("unknown team %q in group %s", nameA, grp.Group))
					return
				}
				tB, okB := TeamsDB[nameB]
				if !okB {
					setGroupErr(fmt.Errorf("unknown team %q in group %s", nameB, grp.Group))
					return
				}
				matchSeed := baseSeed + int64(idx+1)*1000003 + int64(i*17+j)
				res, err := simulateMatchExecution(ctx, weights, tA, tB, 7000, matchSeed, parallelStages)
				if err != nil {
					setGroupErr(err)
					return
				}

				if res.WinProbA > res.WinProbB && res.WinProbA > res.DrawProb {
					standings[nameA].Points += 3
				} else if res.WinProbB > res.WinProbA && res.WinProbB > res.DrawProb {
					standings[nameB].Points += 3
				} else {
					standings[nameA].Points += 1
					standings[nameB].Points += 1
				}
				standings[nameA].GF += res.ExpectedGoalA
				standings[nameA].GD += (res.ExpectedGoalA - res.ExpectedGoalB)
				standings[nameB].GF += res.ExpectedGoalB
				standings[nameB].GD += (res.ExpectedGoalB - res.ExpectedGoalA)
			}
		}

		groupSorted := make([]GroupStanding, 0, len(standings))
		for _, v := range standings {
			groupSorted = append(groupSorted, *v)
		}
		sortStandings(groupSorted)
		groupSlices[idx] = groupSorted
	}

	if parallelStages {
		var groupWG sync.WaitGroup
		for gIdx, g := range TournamentGroups {
			groupWG.Add(1)
			go func(idx int, grp Group) {
				defer groupWG.Done()
				computeGroup(idx, grp)
			}(gIdx, g)
		}
		groupWG.Wait()
	} else {
		for gIdx, g := range TournamentGroups {
			computeGroup(gIdx, g)
		}
	}

	if err := ctx.Err(); err != nil {
		return TournamentResponse{}, err
	}
	if groupErr != nil {
		return TournamentResponse{}, groupErr
	}

	groupsResult := make(map[string][]GroupStanding, len(TournamentGroups))
	allThirds := make([]GroupStanding, 0, len(TournamentGroups))
	for idx, g := range TournamentGroups {
		groupSorted := groupSlices[idx]
		groupsResult[g.Group] = groupSorted
		if len(groupSorted) >= 3 {
			allThirds = append(allThirds, groupSorted[2])
		}
	}

	sortStandings(allThirds)

	winners := make([]string, 0, 12)
	runners := make([]string, 0, 12)
	for _, letter := range []string{"A", "B", "C", "D", "E", "F", "G", "H", "I", "J", "K", "L"} {
		if group, ok := groupsResult[letter]; ok && len(group) >= 2 {
			winners = append(winners, group[0].TeamName)
			runners = append(runners, group[1].TeamName)
		}
	}

	if len(winners) < 12 || len(runners) < 12 || len(allThirds) < 8 {
		return TournamentResponse{Groups: groupsResult}, nil
	}

	thirds := make([]string, 8)
	for i := 0; i < 8; i++ {
		thirds[i] = allThirds[i].TeamName
	}

	qualified32 := make([]string, 32)
	qualified32[0], qualified32[1] = winners[0], thirds[0]
	qualified32[2], qualified32[3] = runners[1], runners[2]
	qualified32[4], qualified32[5] = winners[3], thirds[1]
	qualified32[6], qualified32[7] = runners[4], runners[5]
	qualified32[8], qualified32[9] = winners[6], thirds[2]
	qualified32[10], qualified32[11] = runners[7], runners[8]
	qualified32[12], qualified32[13] = winners[9], thirds[3]
	qualified32[14], qualified32[15] = runners[10], runners[11]
	qualified32[16], qualified32[17] = winners[1], thirds[4]
	qualified32[18], qualified32[19] = runners[0], runners[3]
	qualified32[20], qualified32[21] = winners[4], thirds[5]
	qualified32[22], qualified32[23] = runners[6], runners[9]
	qualified32[24], qualified32[25] = winners[7], thirds[6]
	qualified32[26], qualified32[27] = winners[2], winners[5]
	qualified32[28], qualified32[29] = winners[8], thirds[7]
	qualified32[30], qualified32[31] = winners[10], winners[11]

	round32, conf32, err := simulatePhaseWithContext(ctx, qualified32, weights, "Round of 32", baseSeed+101, parallelStages)
	if err != nil {
		return TournamentResponse{}, err
	}
	round16, conf16, err := simulatePhaseWithContext(ctx, extractWinners(round32), weights, "Round of 16", baseSeed+202, parallelStages)
	if err != nil {
		return TournamentResponse{}, err
	}
	quarters, conf8, err := simulatePhaseWithContext(ctx, extractWinners(round16), weights, "Quarter-Finals", baseSeed+303, parallelStages)
	if err != nil {
		return TournamentResponse{}, err
	}
	semis, conf4, err := simulatePhaseWithContext(ctx, extractWinners(quarters), weights, "Semi-Finals", baseSeed+404, parallelStages)
	if err != nil {
		return TournamentResponse{}, err
	}
	finalPhase, conf2, err := simulatePhaseWithContext(ctx, extractWinners(semis), weights, "Final", baseSeed+505, parallelStages)
	if err != nil {
		return TournamentResponse{}, err
	}

	var final MatchNode
	if len(finalPhase) > 0 {
		final = finalPhase[0]
	}

	avgConf := (conf32 + conf16 + conf8 + conf4 + conf2) / 31.0

	if recordLog {
		addLog(SimulationLog{
			ID:         fmt.Sprintf("TRN-%d", time.Now().UnixNano()),
			Timestamp:  time.Now(),
			Type:       "Tournament",
			Confidence: avgConf,
		})
	}

	return TournamentResponse{
		Groups:           groupsResult,
		Round32:          round32,
		Round16:          round16,
		Quarters:         quarters,
		Semis:            semis,
		Final:            final,
		GlobalConfidence: avgConf,
	}, nil
}

func extractWinners(matches []MatchNode) []string {
	winners := make([]string, 0, len(matches))
	for _, m := range matches {
		winners = append(winners, m.Winner)
	}
	return winners
}

func simulatePhaseMatch(ctx context.Context, nameA, nameB string, weights SimulationRequest, phaseName string, phaseSeed int64, matchIdx int, parallelMatch bool) (MatchNode, float64, error) {
	tA, okA := TeamsDB[nameA]
	if !okA {
		return MatchNode{}, 0, fmt.Errorf("unknown team %q in %s", nameA, phaseName)
	}
	tB, okB := TeamsDB[nameB]
	if !okB {
		return MatchNode{}, 0, fmt.Errorf("unknown team %q in %s", nameB, phaseName)
	}

	res, err := simulateMatchExecution(ctx, weights, tA, tB, 7000, phaseSeed+int64(matchIdx*2), parallelMatch)
	if err != nil {
		return MatchNode{}, 0, err
	}

	winner := tA.Name
	matchConf := res.WinProbA
	if res.WinProbB > res.WinProbA {
		winner = tB.Name
		matchConf = res.WinProbB
	} else if res.WinProbB == res.WinProbA {
		// Per-match deterministic PCG tie-breaker keeps parallel knockout simulation race-free.
		tieRand := rand.New(rand.NewPCG(uint64(phaseSeed)^uint64(matchIdx+1)*0x517cc1b727220a95, uint64(phaseSeed)+uint64(matchIdx+1)*0x9e3779b97f4a7c15+1))
		if tieRand.Float64() > 0.5 {
			winner = tB.Name
			matchConf = res.WinProbB
		}
	}

	return MatchNode{
		Phase:  phaseName,
		TeamA:  tA.Name,
		TeamB:  tB.Name,
		ScoreA: res.ExpectedGoalA,
		ScoreB: res.ExpectedGoalB,
		Winner: winner,
	}, matchConf, nil
}

func simulatePhaseWithContext(ctx context.Context, teams []string, weights SimulationRequest, phaseName string, phaseSeed int64, parallelStages bool) ([]MatchNode, float64, error) {
	numMatches := len(teams) / 2
	if numMatches == 0 {
		return nil, 0, nil
	}

	matches := make([]MatchNode, numMatches)
	confs := make([]float64, numMatches)
	errs := make([]error, numMatches)

	if parallelStages && numMatches > 1 {
		var wg sync.WaitGroup
		for m := 0; m < numMatches; m++ {
			wg.Add(1)
			go func(matchIdx int) {
				defer wg.Done()
				matches[matchIdx], confs[matchIdx], errs[matchIdx] = simulatePhaseMatch(
					ctx, teams[matchIdx*2], teams[matchIdx*2+1], weights, phaseName, phaseSeed, matchIdx, true,
				)
			}(m)
		}
		wg.Wait()
	} else {
		for m := 0; m < numMatches; m++ {
			matches[m], confs[m], errs[m] = simulatePhaseMatch(
				ctx, teams[m*2], teams[m*2+1], weights, phaseName, phaseSeed, m, parallelStages,
			)
		}
	}

	var totalConfidence float64
	for m := 0; m < numMatches; m++ {
		if errs[m] != nil {
			return nil, 0, errs[m]
		}
		totalConfidence += confs[m]
	}
	return matches, totalConfidence, nil
}
