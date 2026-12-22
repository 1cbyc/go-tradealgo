package paper

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/1cbyc/trade-algo-go/internal/engine"
	"github.com/1cbyc/trade-algo-go/internal/models"
	"github.com/1cbyc/trade-algo-go/internal/report"
	"github.com/1cbyc/trade-algo-go/internal/strategies"
)

// ErrNoRun means nothing has been saved at the path yet.
var ErrNoRun = errors.New("no paper trading run has been saved")

// Config is fixed for the life of a run, so its results mean one thing.
type Config struct {
	Products []string            `json:"products"`
	Strategy strategies.Settings `json:"strategy"`
	Engine   engine.Config       `json:"engine"`
}

// State is a whole run. It is saved to disk so a restart carries on from it.
type State struct {
	Config       Config               `json:"config"`
	StartedAt    time.Time            `json:"started_at"`
	UpdatedAt    time.Time            `json:"updated_at"`
	HistoryStart time.Time            `json:"history_start"`
	LastBar      map[string]time.Time `json:"last_bar"`
	Engine       *engine.State        `json:"engine"`
	Hold         *engine.Hold         `json:"hold"`
	Samples      []models.Sample      `json:"samples"`
}

func Load(path string) (*State, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNoRun
	}
	if err != nil {
		return nil, err
	}
	state := &State{}
	if err := json.Unmarshal(data, state); err != nil {
		return nil, fmt.Errorf("%s is damaged: %w", path, err)
	}
	if state.Engine == nil || state.Hold == nil || state.LastBar == nil {
		return nil, fmt.Errorf("%s is not a paper trading run", path)
	}
	return state, nil
}

// save replaces the file in one step, so a crash cannot leave half of it.
func (s *State) save(path string) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), "paper-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func sameConfig(a, b Config) bool {
	x, errX := json.Marshal(a)
	y, errY := json.Marshal(b)
	return errX == nil && errY == nil && reflect.DeepEqual(x, y)
}

// Report measures the run up to its latest price.
func (s *State) Report() (report.Report, bool) {
	if len(s.Samples) == 0 {
		return report.Report{}, false
	}
	now := models.Sample{Time: s.UpdatedAt, Equity: s.Engine.Equity(), Benchmark: s.Hold.Equity(s.Engine.Prices)}
	samples := append(append([]models.Sample{}, s.Samples...), now)
	return report.New(s.Config.Engine.Cash, s.Engine, samples), true
}
