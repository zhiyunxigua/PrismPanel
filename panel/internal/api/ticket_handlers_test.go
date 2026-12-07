package api

import (
	"strings"
	"testing"

	"PrismPanel/internal/playerdata"
	"PrismPanel/internal/store"
)

func TestCanHandleTicket(t *testing.T) {
	playerUUID := "00000000-0000-4000-8000-000000000001"
	assigned := "00000000-0000-4000-8000-000000000099"
	ticket := playerdata.Ticket{Type: "bug", PlayerUUID: playerUUID}
	admin := store.User{GroupCode: store.GroupAdmin}
	operator := store.User{GroupCode: store.GroupOperator}
	binding := &store.PlayerBinding{UserID: operator.ID, PlayerUUID: "00000000-0000-4000-8000-000000000002"}

	if !canHandleTicket(store.User{GroupCode: store.GroupSuperAdmin}, nil, nil, ticket) {
		t.Fatal("super admin should handle every ticket")
	}
	if canHandleTicket(admin, nil, nil, ticket) {
		t.Fatal("user without grants should not handle tickets")
	}
	if !canHandleTicket(admin, nil, []store.TicketGrant{{UserID: admin.ID, TicketType: "bug"}}, ticket) {
		t.Fatal("type grant should allow handling matching tickets")
	}
	if canHandleTicket(admin, nil, []store.TicketGrant{{UserID: admin.ID, TicketType: "report"}}, ticket) {
		t.Fatal("type grant must not allow other types")
	}
	if !canHandleTicket(admin, nil, []store.TicketGrant{{UserID: admin.ID, TicketType: "*", PlayerUUID: playerUUID}}, ticket) {
		t.Fatal("player grant should allow that player's tickets")
	}
	if canHandleTicket(admin, nil, []store.TicketGrant{{UserID: admin.ID, TicketType: "*", PlayerUUID: assigned}}, ticket) {
		t.Fatal("player grant must not allow other players")
	}
	assignedTicket := ticket
	assignedTicket.AssignedAdmin = &binding.PlayerUUID
	if !canHandleTicket(operator, binding, nil, assignedTicket) {
		t.Fatal("assigned operator should handle their ticket")
	}
}

func TestNormalizeTicketGrants(t *testing.T) {
	playerUUID := "00000000-0000-4000-8000-000000000001"
	grants, err := normalizeTicketGrants([]store.TicketGrantInput{
		{TicketType: " BUG ", PlayerUUID: ""},
		{TicketType: "bug", PlayerUUID: ""},
		{TicketType: "", PlayerUUID: playerUUID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(grants) != 2 {
		t.Fatalf("expected deduped grants, got %#v", grants)
	}
	if grants[0].TicketType != "bug" || grants[1].TicketType != "*" {
		t.Fatalf("unexpected grants: %#v", grants)
	}
	if _, err := normalizeTicketGrants([]store.TicketGrantInput{{TicketType: "Bad Type!"}}); err == nil {
		t.Fatal("expected invalid ticket type to be rejected")
	}
	if _, err := normalizeTicketGrants([]store.TicketGrantInput{{TicketType: "*", PlayerUUID: "bad"}}); err == nil {
		t.Fatal("expected invalid player uuid to be rejected")
	}
}

func TestTicketTypesContainsDefaultsAndTickets(t *testing.T) {
	types := ticketTypes([]playerdata.Ticket{{Type: "bug"}, {Type: "custom"}}, []store.TicketGrant{{TicketType: "appeal"}, {TicketType: "*"}})
	joined := strings.Join(types, ",")
	for _, expected := range []string{"bug", "custom", "appeal", "feedback"} {
		if !strings.Contains(joined, expected) {
			t.Fatalf("expected %q in %q", expected, joined)
		}
	}
	if strings.Contains(joined, "*") {
		t.Fatalf("wildcard should not be listed as a type: %q", joined)
	}
}
