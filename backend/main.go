package main

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/cors"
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
}

type SimulationResponse struct {
	WinProbA      float64 `json:"winProbA"`
	WinProbB      float64 `json:"winProbB"`
	DrawProb      float64 `json:"drawProb"`
	ExpectedGoalA float64 `json:"expectedGoalA"`
	ExpectedGoalB float64 `json:"expectedGoalB"`
	Analysis      string  `json:"analysis"`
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
	Weights SimulationRequest `json:"weights"`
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

		teamA, okA := TeamsDB[req.TeamA]
		teamB, okB := TeamsDB[req.TeamB]
		if !okA || !okB {
			return c.Status(400).JSON(fiber.Map{"error": "Team not found"})
		}

		res := simulateMatchConcurrent(*req, teamA, teamB, 10000)
		return c.JSON(res)
	})

	app.Post("/api/tournament", func(c *fiber.Ctx) error {
		req := new(TournamentRequest)
		if err := c.BodyParser(req); err != nil {
			return c.Status(400).JSON(fiber.Map{"error": "Invalid request"})
		}

		res := simulateTournament(req.Weights)
		return c.JSON(res)
	})

	app.Post("/api/backtest", func(c *fiber.Ctx) error {
		req := new(TournamentRequest)
		if err := c.BodyParser(req); err != nil {
			return c.Status(400).JSON(fiber.Map{"error": "Invalid request"})
		}

		return c.JSON(simulateBacktest(req.Weights, 100, 20))
	})

	return app
}

func main() {
	loadData()
	app := setupApp()
	log.Fatal(app.Listen(":8080"))
}

type matchWorkerTotals struct {
	winsA   int
	winsB   int
	draws   int
	totalGA float64
	totalGB float64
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
	modA, modB := calculateModifiers(req, teamA, teamB)
	if iterations <= 0 {
		return SimulationResponse{
			Analysis: buildMatchAnalysis(req, teamA, teamB, modA, modB, 0, 0, 0),
		}
	}

	numWorkers := 10
	if iterations < numWorkers {
		numWorkers = iterations
	}

	baseIters := iterations / numWorkers
	rem := iterations % numWorkers

	crisisA := effectiveCrisisModifier(teamA)
	crisisB := effectiveCrisisModifier(teamB)
	baseScoreA := ((teamA.BaseElo * req.EloWeight) + (teamA.OptaRating * 10 * req.OptaWeight) + (teamA.SocioScore * 100 * req.SocioWeight)) * modA * crisisA
	baseScoreB := ((teamB.BaseElo * req.EloWeight) + (teamB.OptaRating * 10 * req.OptaWeight) + (teamB.SocioScore * 100 * req.SocioWeight)) * modB * crisisB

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
			// Distinct non-zero stride per worker prevents identical PRNG seeds across concurrent goroutines.
			workerSeed := baseSeed + int64(workerIdx+1)*1140071481932319848
			localRand := rand.New(rand.NewSource(workerSeed))
			var local matchWorkerTotals

			for i := 0; i < workerIters; i++ {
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

				if int(gA) > int(gB) {
					local.winsA++
				} else if int(gB) > int(gA) {
					local.winsB++
				} else {
					local.draws++
				}
			}

			workerResults[workerIdx] = local
		}(w, iters)
	}

	wg.Wait()

	var winsA, winsB, draws int
	var totalGA, totalGB float64
	for _, wr := range workerResults {
		winsA += wr.winsA
		winsB += wr.winsB
		draws += wr.draws
		totalGA += wr.totalGA
		totalGB += wr.totalGB
	}

	winProbA := float64(winsA) / float64(iterations)
	winProbB := float64(winsB) / float64(iterations)
	drawProb := float64(draws) / float64(iterations)

	return SimulationResponse{
		WinProbA:      winProbA,
		WinProbB:      winProbB,
		DrawProb:      drawProb,
		ExpectedGoalA: totalGA / float64(iterations),
		ExpectedGoalB: totalGB / float64(iterations),
		Analysis:      buildMatchAnalysis(req, teamA, teamB, modA, modB, winProbA, winProbB, drawProb),
	}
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
			for range jobs {
				res := simulateTournament(weights)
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

	deterministicWeights := weights
	deterministicWeights.RandomWeight = 0.0
	mostProbable := simulateTournament(deterministicWeights)

	execTime := time.Since(start).Milliseconds()
	avgSurprise := 1.0 - (totalConfidence / float64(totalSims))

	return BacktestResponse{
		SimulationsRun:         totalSims,
		ChampionCounts:         championCounts,
		AverageSurpriseFactor:  avgSurprise,
		ExecutionTimeMs:        execTime,
		MostProbableTournament: mostProbable,
	}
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
	groupsResult := make(map[string][]GroupStanding)
	var allThirds []GroupStanding

	for _, g := range TournamentGroups {
		standings := make(map[string]*GroupStanding)
		for _, t := range g.Teams {
			standings[t] = &GroupStanding{TeamName: t}
		}

		for i := 0; i < len(g.Teams); i++ {
			for j := i + 1; j < len(g.Teams); j++ {
				tA := TeamsDB[g.Teams[i]]
				tB := TeamsDB[g.Teams[j]]
				res := simulateMatchConcurrent(weights, tA, tB, 7000)

				if res.WinProbA > res.WinProbB && res.WinProbA > res.DrawProb {
					standings[tA.Name].Points += 3
				} else if res.WinProbB > res.WinProbA && res.WinProbB > res.DrawProb {
					standings[tB.Name].Points += 3
				} else {
					standings[tA.Name].Points += 1
					standings[tB.Name].Points += 1
				}
				standings[tA.Name].GF += res.ExpectedGoalA
				standings[tA.Name].GD += (res.ExpectedGoalA - res.ExpectedGoalB)
				standings[tB.Name].GF += res.ExpectedGoalB
				standings[tB.Name].GD += (res.ExpectedGoalB - res.ExpectedGoalA)
			}
		}

		groupSorted := make([]GroupStanding, 0, len(standings))
		for _, v := range standings {
			groupSorted = append(groupSorted, *v)
		}
		sortStandings(groupSorted)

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
		return TournamentResponse{Groups: groupsResult}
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

	tieRand := rand.New(rand.NewSource(time.Now().UnixNano()))

	round32, conf32 := simulatePhase(qualified32, weights, "Round of 32", tieRand)
	round16, conf16 := simulatePhase(extractWinners(round32), weights, "Round of 16", tieRand)
	quarters, conf8 := simulatePhase(extractWinners(round16), weights, "Quarter-Finals", tieRand)
	semis, conf4 := simulatePhase(extractWinners(quarters), weights, "Semi-Finals", tieRand)
	finalPhase, conf2 := simulatePhase(extractWinners(semis), weights, "Final", tieRand)

	var final MatchNode
	if len(finalPhase) > 0 {
		final = finalPhase[0]
	}

	avgConf := (conf32 + conf16 + conf8 + conf4 + conf2) / 31.0

	addLog(SimulationLog{
		ID:         fmt.Sprintf("TRN-%d", time.Now().UnixNano()),
		Timestamp:  time.Now(),
		Type:       "Tournament",
		Confidence: avgConf,
	})

	return TournamentResponse{
		Groups:           groupsResult,
		Round32:          round32,
		Round16:          round16,
		Quarters:         quarters,
		Semis:            semis,
		Final:            final,
		GlobalConfidence: avgConf,
	}
}

func extractWinners(matches []MatchNode) []string {
	winners := make([]string, 0, len(matches))
	for _, m := range matches {
		winners = append(winners, m.Winner)
	}
	return winners
}

func simulatePhase(teams []string, weights SimulationRequest, phaseName string, tieRand *rand.Rand) ([]MatchNode, float64) {
	var matches []MatchNode
	var totalConfidence float64
	for i := 0; i+1 < len(teams); i += 2 {
		tA := TeamsDB[teams[i]]
		tB := TeamsDB[teams[i+1]]
		res := simulateMatchConcurrent(weights, tA, tB, 7000)

		winner := tA.Name
		matchConf := res.WinProbA
		if res.WinProbB > res.WinProbA {
			winner = tB.Name
			matchConf = res.WinProbB
		} else if res.WinProbB == res.WinProbA && tieRand.Float64() > 0.5 {
			winner = tB.Name
			matchConf = res.WinProbB
		}

		totalConfidence += matchConf

		matches = append(matches, MatchNode{
			Phase:  phaseName,
			TeamA:  tA.Name,
			TeamB:  tB.Name,
			ScoreA: res.ExpectedGoalA,
			ScoreB: res.ExpectedGoalB,
			Winner: winner,
		})
	}
	return matches, totalConfidence
}
