package auth

import (
	"testing"
	"time"

	"PrismPanel/internal/store"
)

func TestAdvanceGuardLadder(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	guard := store.LoginGuard{Username: "alice"}

	guard, blocked := advanceGuard(guard, now)
	if blocked != nil {
		t.Fatalf("first failure must not block: %#v", blocked)
	}
	if guard.Stage != store.LoginStageNormal || guard.FailedAttempts != 1 {
		t.Fatalf("unexpected guard after first failure: %#v", guard)
	}

	guard, blocked = advanceGuard(guard, now)
	if blocked != nil {
		t.Fatalf("second failure must not block: %#v", blocked)
	}
	if guard.Stage != store.LoginStageNormal || guard.FailedAttempts != 2 {
		t.Fatalf("unexpected guard after second failure: %#v", guard)
	}

	guard, blocked = advanceGuard(guard, now)
	if blocked == nil {
		t.Fatal("third failure must trigger a cooldown")
	}
	if guard.Stage != store.LoginStageCooldown {
		t.Fatalf("expected cooldown stage, got %d", guard.Stage)
	}
	if blocked.Stage != store.LoginStageCooldown || blocked.RetryAfter != 60*time.Second {
		t.Fatalf("unexpected cooldown error: %#v", blocked)
	}
	if !blocked.JustTriggered {
		t.Fatal("cooldown must be reported as just triggered")
	}

	if stillBlocked := blockedByGuard(guard, now.Add(30*time.Second)); stillBlocked == nil {
		t.Fatal("cooldown must still block before it expires")
	}
	if expired := blockedByGuard(guard, now.Add(61*time.Second)); expired != nil {
		t.Fatalf("cooldown must expire: %#v", expired)
	}

	afterCooldown := now.Add(61 * time.Second)
	guard, blocked = advanceGuard(guard, afterCooldown)
	if blocked == nil || !blocked.Frozen || blocked.Permanent {
		t.Fatalf("failure after cooldown must trigger a temporary freeze: %#v", blocked)
	}
	if blocked.RetryAfter != 5*time.Minute {
		t.Fatalf("unexpected freeze duration: %s", blocked.RetryAfter)
	}
	if guard.Stage != store.LoginStageFrozen {
		t.Fatalf("expected frozen stage, got %d", guard.Stage)
	}

	if stillBlocked := blockedByGuard(guard, afterCooldown.Add(time.Minute)); stillBlocked == nil ||
		!stillBlocked.Frozen || stillBlocked.Permanent {
		t.Fatalf("temporary freeze must block: %#v", stillBlocked)
	}

	afterFreeze := afterCooldown.Add(5*time.Minute + time.Second)
	if expired := blockedByGuard(guard, afterFreeze); expired != nil {
		t.Fatalf("temporary freeze must expire: %#v", expired)
	}

	guard, blocked = advanceGuard(guard, afterFreeze)
	if blocked == nil || !blocked.Frozen || !blocked.Permanent {
		t.Fatalf("failure after freeze must lock the account: %#v", blocked)
	}
	if guard.Stage != store.LoginStageLocked {
		t.Fatalf("expected locked stage, got %d", guard.Stage)
	}

	// A permanent lock never expires on its own.
	forever := afterFreeze.Add(365 * 24 * time.Hour)
	if stillBlocked := blockedByGuard(guard, forever); stillBlocked == nil || !stillBlocked.Permanent {
		t.Fatalf("permanent lock must not expire: %#v", stillBlocked)
	}
}

func TestAdvanceGuardUnknownUsernameFollowsSameLadder(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	guard := store.LoginGuard{Username: "ghost"}
	for attempt := 1; attempt <= loginFailureThreshold; attempt++ {
		guard, _ = advanceGuard(guard, now)
	}
	if guard.Stage != store.LoginStageCooldown {
		t.Fatalf("unknown names must share the ladder, got stage %d", guard.Stage)
	}
}

func TestBlockedByGuardIgnoresNormalStage(t *testing.T) {
	now := time.Now().UTC()
	if blocked := blockedByGuard(store.LoginGuard{Stage: store.LoginStageNormal}, now); blocked != nil {
		t.Fatalf("normal accounts must not be blocked: %#v", blocked)
	}
}
