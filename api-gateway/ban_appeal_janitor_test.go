package main

import (
	"context"
	"errors"
	"testing"
)

type fakeAppealCloser struct {
	closed int64
	err    error
	calls  int
}

func (f *fakeAppealCloser) CloseStaleBanAppeals(context.Context) (int64, error) {
	f.calls++
	return f.closed, f.err
}

func TestCloseStaleBanAppeals(t *testing.T) {
	if _, err := closeStaleBanAppeals(context.Background(), nil); err == nil {
		t.Fatal("nil store must error")
	}

	store := &fakeAppealCloser{closed: 3}
	closed, err := closeStaleBanAppeals(context.Background(), store)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if closed != 3 || store.calls != 1 {
		t.Fatalf("closed=%d calls=%d, want 3/1", closed, store.calls)
	}

	store = &fakeAppealCloser{err: errors.New("db down")}
	if _, err := closeStaleBanAppeals(context.Background(), store); err == nil {
		t.Fatal("store error must surface")
	}
}
