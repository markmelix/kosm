package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/markmelix/kosm/internal/api"
)

const (
	operationTTL   = time.Hour
	operationLimit = 64
)

var (
	errOperationBusy    = errors.New("a build is running; retry after it completes")
	errOperationLimit   = errors.New("operation history is full; retry later")
	errOperationMissing = errors.New("operation was not found or has expired")
)

type operationStore struct {
	mutex   sync.Mutex
	entries map[string]operationEntry
	running bool
}

type operationEntry struct {
	owner    string
	finished time.Time
	result   operation
}

type operation struct {
	ID      string       `json:"id"`
	State   string       `json:"state"`
	Image   string       `json:"image,omitempty"`
	Service *api.Service `json:"service,omitempty"`
	Error   string       `json:"error,omitempty"`
}

func (s *operationStore) start(
	ctx context.Context, owner string, work func(context.Context) (api.BuildEvent, error),
) (operation, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	if s.running {
		return operation{}, errOperationBusy
	}

	for id, entry := range s.entries {
		if time.Since(entry.finished) >= operationTTL {
			delete(s.entries, id)
		}
	}

	if len(s.entries) >= operationLimit {
		return operation{}, errOperationLimit
	}

	var id [16]byte
	rand.Read(id[:])
	var result operation
	result.ID, result.State = hex.EncodeToString(id[:]), "running"
	s.entries[result.ID] = operationEntry{owner: owner, finished: time.Time{}, result: result}
	s.running = true

	go s.run(context.WithoutCancel(ctx), result, work)

	return result, nil
}

func (s *operationStore) run(
	ctx context.Context,
	result operation,
	work func(context.Context) (api.BuildEvent, error),
) {
	ctx, cancel := context.WithTimeout(ctx, buildTimeout)
	defer cancel()

	event, err := work(ctx)
	if err != nil {
		result.State, result.Error = "failed", err.Error()
	} else {
		result.State, result.Image, result.Service = "succeeded", event.Value, event.Service
	}

	s.mutex.Lock()
	defer s.mutex.Unlock()

	entry := s.entries[result.ID]
	entry.result, entry.finished = result, time.Now()
	s.entries[result.ID] = entry
	s.running = false
}

func (s *operationStore) get(id, owner string) (operation, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	entry, exists := s.entries[id]
	if !exists || entry.owner != owner ||
		(!entry.finished.IsZero() && time.Since(entry.finished) >= operationTTL) {
		return operation{}, errOperationMissing
	}

	return entry.result, nil
}
