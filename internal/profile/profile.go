// Package profile separates synthetic bindings from provisioned HTTPS connections.
package profile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"onec-mcp/internal/domain"
	"onec-mcp/internal/wire"
)

const Analyst = "analyst"
const Accountant = "accountant"

type LiveBase struct {
	domain.Binding
	Endpoint   string `json:"endpoint"`
	Credential string `json:"credential"`
}
type Profile struct {
	LiveBases []LiveBase       `json:"connections,omitempty"`
	Format    string           `json:"format"`
	Persona   string           `json:"persona,omitempty"`
	Bases     []domain.Binding `json:"bases,omitempty"`
}

var Invalid = errors.New("неверный профиль подключения")

// Defaults are the expected bindings provisioned by setup. The simulator
// authenticates a persona and supplies actual IDs independently of this file.
func New(persona string) (Profile, error) {
	p := Profile{Format: "onec-demo/v1", Persona: persona}
	trade := domain.Binding{Base: domain.Base{ID: "demo_ut", Label: "Управление торговлей · демо"}, Instance: "11000000-0000-4000-8000-000000000001", User: "31000000-0000-4000-8000-000000000001"}
	accounts := domain.Binding{Base: domain.Base{ID: "demo_bp", Label: "Бухгалтерия предприятия · демо"}, Instance: "22000000-0000-4000-8000-000000000002", User: "32000000-0000-4000-8000-000000000001"}
	switch persona {
	case Analyst:
		p.Bases = []domain.Binding{trade, accounts}
	case Accountant:
		accounts.User = "32000000-0000-4000-8000-000000000002"
		p.Bases = []domain.Binding{accounts}
	default:
		return Profile{}, Invalid
	}
	return p, nil
}

func Load(path string) (Profile, error) {
	if !filepath.IsAbs(path) {
		return Profile{}, errors.New("укажите абсолютный путь к профилю")
	}
	f, err := os.Open(path)
	if err != nil {
		return Profile{}, errors.New("не удалось открыть профиль")
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 16385))
	if err != nil || len(raw) > 16384 || !wire.Valid(raw) {
		return Profile{}, Invalid
	}
	var p Profile
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&p) != nil {
		return Profile{}, Invalid
	}
	if p.Format == LiveFormat {
		return p, ValidateLive(p)
	}
	if len(p.LiveBases) > 0 {
		return Profile{}, Invalid
	}
	defaults, err := New(p.Persona)
	if err != nil || p.Format != defaults.Format || len(p.Bases) == 0 {
		return Profile{}, Invalid
	}
	allowed := map[string]string{}
	for _, b := range defaults.Bases {
		allowed[b.ID] = b.Label
	}
	for _, b := range p.Bases {
		if b.Label == "" || allowed[b.ID] != b.Label || b.Instance == "" || b.User == "" {
			return Profile{}, Invalid
		}
		delete(allowed, b.ID)
	}
	return p, nil
}

// SaveNew is idempotent for identical files and never clobbers a different binding.
func SaveNew(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return SaveFile(path, append(data, '\n'))
}

// SaveFile writes a new configuration fragment without replacing an edited file.
func SaveFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		if prev, e := os.ReadFile(path); e == nil && bytes.Equal(prev, data) {
			return nil
		}
		return fmt.Errorf("файл %s уже существует с другими настройками. Выберите другую папку", filepath.Base(path))
	}
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		os.Remove(path)
		return errors.New("не удалось записать настройки")
	}
	return nil
}
