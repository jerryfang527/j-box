package configapi

import (
	"context"
	"log"
	"strings"
	"time"

	"jbox/internal/storage"
)

// shouldAutoUpdateSub reports whether a subscription is due for automatic refresh at now.
func shouldAutoUpdateSub(sub storage.Subscription, now time.Time) bool {
	if !sub.Enabled || !sub.AutoUpdate.Enabled || strings.TrimSpace(sub.URL) == "" {
		return false
	}
	if strings.TrimSpace(sub.UpdatedAt) == "" {
		return true
	}
	lastUTC, err := time.Parse(time.RFC3339, strings.TrimSpace(sub.UpdatedAt))
	if err != nil {
		return true
	}

	loc := now.Location()
	lastLocal := lastUTC.In(loc)
	days := sub.AutoUpdate.Days
	if days <= 0 {
		days = 1
	}
	hour := sub.AutoUpdate.Hour
	if hour < 0 {
		hour = 0
	} else if hour > 23 {
		hour = 23
	}

	nowDate := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	lastDate := time.Date(lastLocal.Year(), lastLocal.Month(), lastLocal.Day(), 0, 0, 0, 0, loc)
	daysElapsed := int(nowDate.Sub(lastDate).Hours() / 24)

	if daysElapsed > days {
		return true
	}
	todaySlot := time.Date(now.Year(), now.Month(), now.Day(), hour, 0, 0, 0, loc)
	if daysElapsed == days {
		return !now.Before(todaySlot)
	}
	if daysElapsed == 0 && days == 1 {
		return lastLocal.Before(todaySlot) && !now.Before(todaySlot)
	}
	return false
}

// StartAutoUpdateLoop periodically checks all enabled subscriptions and refreshes those
// whose AutoUpdate schedule (days + hour) is due, then reloads the active kernel.
func (s *Service) StartAutoUpdateLoop(ctx context.Context) {
	lastFailAttempt := map[string]time.Time{}

	runCheck := func() {
		subs, err := s.store.ListSubscriptions()
		if err != nil {
			return
		}
		now := time.Now()
		updatedAny := false
		for _, sub := range subs {
			if ctx.Err() != nil {
				return
			}
			if !shouldAutoUpdateSub(sub, now) {
				continue
			}
			if t, ok := lastFailAttempt[sub.ID]; ok && time.Since(t) < 30*time.Minute {
				continue
			}
			if err := s.fetchAndSaveSub(sub); err != nil {
				lastFailAttempt[sub.ID] = time.Now()
				log.Printf("[sub-autoupdate] refresh %q failed: %v", sub.Name, err)
				continue
			}
			delete(lastFailAttempt, sub.ID)
			log.Printf("[sub-autoupdate] refreshed %q successfully", sub.Name)
			updatedAny = true
		}
		if updatedAny {
			s.notifyConfigChanged()
		}
	}

	select {
	case <-ctx.Done():
		return
	case <-time.After(30 * time.Second):
		runCheck()
	}

	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runCheck()
		}
	}
}
