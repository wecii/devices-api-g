package device

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestApply(t *testing.T) {
	name, same, long, empty, nul := "  New  ", " Router ", strings.Repeat("é", 256), " \t ", "x\x00"
	available, inUse, inactive, invalid := Available, InUse, Inactive, State("broken")
	for _, tc := range []struct {
		name      string
		current   State
		changes   Changes
		wantName  string
		wantState State
		wantErr   error
	}{
		{"enter in use and rename", Available, Changes{Name: &name, State: &inUse}, "New", InUse, nil},
		{"leave in use and rename", InUse, Changes{Name: &name, State: &available}, "", "", ErrInUseUpdate},
		{"leave in use", InUse, Changes{State: &inactive}, "Router", Inactive, nil},
		{"same normalized name", InUse, Changes{Name: &same}, "Router", InUse, nil},
		{"rename in use", InUse, Changes{Name: &name}, "", "", ErrInUseUpdate},
		{"long name", Available, Changes{Name: &long}, "", "", ErrInvalid},
		{"blank brand", Available, Changes{Brand: &empty}, "", "", ErrInvalid},
		{"NUL brand", Available, Changes{Brand: &nul}, "", "", ErrInvalid},
		{"invalid state", Available, Changes{State: &invalid}, "", "", ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := Device{ID: "id", Name: "Router", Brand: "Acme", State: tc.current, CreatedAt: time.Now()}
			got, err := tc.changes.apply(current)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if err == nil && (got.Name != tc.wantName || got.State != tc.wantState || got.ID != current.ID ||
				got.Brand != current.Brand || got.CreatedAt != current.CreatedAt) {
				t.Fatalf("unexpected device: %+v", got)
			}
		})
	}
}
