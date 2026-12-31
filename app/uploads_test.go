package app

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Hold the last slot while the first write is in progress.
type blockedUpload struct {
	*blobs
	started chan string
	release chan error
	first   atomic.Bool
}

func (b *blockedUpload) Put(ctx context.Context, key string, data []byte) error {
	if b.first.CompareAndSwap(false, true) {
		b.started <- key
		select {
		case err := <-b.release:
			if err != nil {
				return err
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return b.blobs.Put(ctx, key, data)
}

func TestUploadReservesQuotaUntilWriteFinishes(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	files := &blobs{files: map[string][]byte{}}
	a := &App{attachments: files}
	upload := func(user string) error {
		_, err := a.Upload(ctx, user, "note.txt", "text/plain", []byte("ok"))
		return err
	}
	for range maxPendingUploads - 1 {
		if err := upload("u"); err != nil {
			t.Fatal(err)
		}
	}
	b := &blockedUpload{blobs: files, started: make(chan string, 1), release: make(chan error, 1)}
	a.attachments = b
	done := make(chan error, 1)
	go func() { done <- upload("u") }()
	select {
	case key := <-b.started:
		id := strings.TrimPrefix(key, uploadKey("u", ""))
		if _, _, err := a.takeUpload(ctx, "u", id); !errors.Is(err, ErrInvalidMessage) {
			t.Fatalf("unfinished upload became available: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := upload("u"); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("exceeded pending upload quota: %v", err)
	}
	if err := upload("other"); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("write failed")
	b.release <- failure
	if err := <-done; !errors.Is(err, failure) {
		t.Fatalf("upload failure: %v", err)
	}
	if err := upload("u"); err != nil {
		t.Fatalf("failed write leaked its slot: %v", err)
	}
	if err := upload("u"); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("quota after retry: %v", err)
	}
}
