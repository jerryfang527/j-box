package configapi

import (
	"testing"
	"time"

	"jbox/internal/storage"
)

func TestShouldAutoUpdateSub(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	mkSub := func(enabled, au bool, days, hour int, updatedAt string) storage.Subscription {
		return storage.Subscription{
			ID:        "s1",
			Name:      "飞鸟云",
			URL:       "https://example.com/sub",
			Enabled:   enabled,
			UpdatedAt: updatedAt,
			AutoUpdate: storage.AutoUpdateConfig{
				Enabled: au,
				Days:    days,
				Hour:    hour,
				Mode:    "days",
			},
		}
	}

	cases := []struct {
		name string
		sub  storage.Subscription
		now  time.Time
		want bool
	}{
		{
			name: "disabled auto update",
			sub:  mkSub(true, false, 1, 3, "2026-12-06T14:57:31Z"),
			now:  time.Date(2026, 12, 7, 22, 0, 0, 0, cst),
			want: false,
		},
		{
			name: "yesterday before today 03:00 slot",
			sub:  mkSub(true, true, 1, 3, "2026-12-06T14:57:31Z"), // 22:57 CST
			now:  time.Date(2026, 12, 7, 2, 55, 0, 0, cst),
			want: false,
		},
		{
			name: "yesterday after today 03:00 slot",
			sub:  mkSub(true, true, 1, 3, "2026-12-06T14:57:31Z"), // 22:57 CST
			now:  time.Date(2026, 12, 7, 3, 5, 0, 0, cst),
			want: true,
		},
		{
			name: "already updated today after 03:00",
			sub:  mkSub(true, true, 1, 3, "2026-12-06T19:05:00Z"), // 2026-12-07 03:05 CST
			now:  time.Date(2026, 12, 7, 22, 0, 0, 0, cst),
			want: false,
		},
		{
			name: "every 3 days not due yet",
			sub:  mkSub(true, true, 3, 4, "2026-12-05T20:05:00Z"), // 2026-12-06 04:05 CST
			now:  time.Date(2026, 12, 8, 10, 0, 0, 0, cst),
			want: false,
		},
		{
			name: "every 3 days due on day 3 after hour",
			sub:  mkSub(true, true, 3, 4, "2026-12-04T20:05:00Z"), // 2026-12-05 04:05 CST
			now:  time.Date(2026, 12, 8, 4, 1, 0, 0, cst),
			want: true,
		},
		{
			name: "missed multiple days catch-up",
			sub:  mkSub(true, true, 1, 3, "2026-12-05T00:00:00Z"),
			now:  time.Date(2026, 12, 7, 1, 0, 0, 0, cst),
			want: true,
		},
	}

	for _, tc := range cases {
		if got := shouldAutoUpdateSub(tc.sub, tc.now); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
