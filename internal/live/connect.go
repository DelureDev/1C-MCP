package live

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"onec-mcp/internal/domain"
	"onec-mcp/internal/onec"
	"onec-mcp/internal/profile"
	"os"
	"path/filepath"
)

// Connect never changes an existing binding. Profile updates are serialized locally.
func Connect(ctx context.Context, dir, base, label, endpoint, instance string) error {
	transport := Transport()
	defer transport.CloseIdleConnections()
	return connect(ctx, dir, base, label, endpoint, instance, Prompt, NativeStore{}, transport)
}
func connect(ctx context.Context, dir, base, label, endpoint, instance string, prompt func() (Secret, error), store Store, transport http.RoundTripper) error {
	if !filepath.IsAbs(dir) {
		return errors.New("укажите абсолютный каталог профиля")
	}
	u, e := profile.CanonicalEndpoint(endpoint)
	if e != nil {
		return e
	}
	b := profile.LiveBase{Binding: domain.Binding{Base: domain.Base{ID: base, Label: label}, Instance: instance, User: domain.CallID()}, Endpoint: u}
	b.Credential = profile.CredentialTarget(b)
	p := profile.Profile{Format: profile.LiveFormat, LiveBases: []profile.LiveBase{b}}
	if e := profile.ValidateLive(p); e != nil {
		return e
	}
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	lock, e := os.OpenFile(filepath.Join(dir, ".connect.lock"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return errors.New("профиль занят другим подключением. Проверьте .connect.lock")
	}
	lock.Close()
	defer os.Remove(filepath.Join(dir, ".connect.lock"))
	path := filepath.Join(dir, "profile.json")
	var previous *profile.LiveBase
	if _, e = os.Stat(path); e == nil {
		p, e = profile.Load(path)
		if e != nil || p.Format != profile.LiveFormat {
			return profile.Invalid
		}
		for _, old := range p.LiveBases {
			if old.ID == base {
				if old.Endpoint == u && old.Instance == instance && old.Label == label {
					previous = &old
					continue
				}
				return errors.New("привязка уже существует. Используйте другой base или каталог")
			}
			if old.Endpoint == u || old.Instance == instance {
				return errors.New("этот адрес или экземпляр уже зарегистрирован")
			}
		}
	} else if !os.IsNotExist(e) {
		return e
	} else {
		p.LiveBases = nil
	}
	s, e := prompt()
	if e != nil {
		return e
	}

	c, e := onec.New(u, s.Login, s.Password, transport)
	if e != nil {
		return e
	}
	i, f := c.Info(ctx, domain.CallID())
	if f != nil {
		return f
	}
	if i.Instance != instance || previous != nil && previous.User != i.User {
		return domain.Changed
	}
	if previous != nil {
		// Successful reauthentication can repair a deleted credential or a changed password.
		return store.Write(previous.Credential, s)
	}
	b.User = i.User
	b.Credential = profile.CredentialTarget(b)
	p.LiveBases = append(p.LiveBases, b)
	if e := profile.ValidateLive(p); e != nil {
		return e
	}
	data, e := json.MarshalIndent(p, "", "  ")
	if e != nil {
		return e
	}
	data = append(data, '\n')
	if len(data) > 16384 {
		return profile.Invalid
	}
	tmp, e := os.CreateTemp(dir, ".profile-*")
	if e != nil {
		return e
	}
	defer os.Remove(tmp.Name())
	if _, e = tmp.Write(data); e != nil {
		tmp.Close()
		return e
	}
	if e = tmp.Close(); e != nil {
		return e
	}
	if e = store.Write(b.Credential, s); e != nil {
		return e
	}
	return os.Rename(tmp.Name(), path)
}
