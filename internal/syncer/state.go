package syncer

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// StateFile records what was last synced. It is meant to be committed so
// that every clone agrees on which Canvas object each file corresponds to.
const StateFile = ".canvas-state.json"

// Entry links a local file to a Canvas object as of the last sync.
//
// Canvas rewrites submitted HTML (sanitizing it and adding attributes), so a
// pushed body never round-trips byte for byte. Changes are therefore detected
// by comparing the local file against Hash and the Canvas object's version
// (see kind.Remote) against Version, never by comparing HTML.
type Entry struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Hash    string `json:"hash"`
	Version string `json:"version"`
	// Content is the hash of a Located kind's file contents, when Hash
	// also covers its attributes, so that push uploads only new contents.
	Content string `json:"content,omitempty"`
}

type State struct {
	Entries map[string]*Entry `json:"entries"`
}

func LoadState(path string) (*State, error) {
	s := &State{}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		if err := json.Unmarshal(data, s); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	if s.Entries == nil {
		s.Entries = map[string]*Entry{}
	}
	return s, nil
}

func (s *State) Save(path string) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}
