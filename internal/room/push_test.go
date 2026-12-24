package room

import (
	"testing"
	"time"

	"dkst/room/internal/store"
)

func TestPushWindow(t *testing.T) {
	o := store.Obj{"start_time": "09:00", "end_time": "22:00", "zone": "Asia/Seoul"}
	for _, tc := range []struct {
		hour, minute int
		want         bool
	}{
		{8, 59, false}, {9, 0, true}, {21, 59, true}, {22, 0, false}, {0, 0, false},
	} {
		now := time.Date(2026, 12, 24, tc.hour-9, tc.minute, 0, 0, time.UTC)
		if pushAllowed(o, now) != tc.want {
			t.Errorf("Seoul %02d:%02d", tc.hour, tc.minute)
		}
		night := store.Obj{"start_time": "22:00", "end_time": "09:00", "zone": "Asia/Seoul"}
		if pushAllowed(night, now) == tc.want {
			t.Errorf("overnight %02d:%02d", tc.hour, tc.minute)
		}
		if !pushAllowed(store.Obj{}, now) {
			t.Fatal("all day")
		}
	}
}
