package store

import "testing"

func TestAuditAlertPolicy(t *testing.T) {
	cases := []struct {
		name      string
		action    string
		detail    map[string]any
		wantAlert bool
		wantSev   string
	}{
		{
			name: "create super admin is critical", action: "user.create",
			detail:    map[string]any{"group_code": "super_admin"},
			wantAlert: true, wantSev: "critical",
		},
		{
			name: "create observer is high", action: "user.create",
			detail:    map[string]any{"group_code": "observer"},
			wantAlert: true, wantSev: "high",
		},
		{
			name: "permission change is critical", action: "user.permission.update",
			wantAlert: true, wantSev: "critical",
		},
		{
			name: "op command is critical", action: "console.command",
			detail:    map[string]any{"command": "/op Notch"},
			wantAlert: true, wantSev: "critical",
		},
		{
			name: "plain console command is high", action: "console.command",
			detail:    map[string]any{"command": "/say hello"},
			wantAlert: true, wantSev: "high",
		},
		{
			name: "console subscribe is not an alert", action: "console.subscribe",
			wantAlert: false,
		},
		{
			name: "ordinary config update is not an alert", action: "server.update",
			wantAlert: false,
		},
		{
			name: "unknown action is not an alert", action: "something.else",
			wantAlert: false,
		},
		{
			name: "login freeze is critical", action: "auth.login.frozen",
			wantAlert: true, wantSev: "critical",
		},
		{
			name: "file delete is high", action: "file.delete",
			wantAlert: true, wantSev: "high",
		},
		{
			name: "plugin upload jar is high", action: "plugin.upload",
			wantAlert: true, wantSev: "high",
		},
		{
			name: "plugin instance upload is high", action: "plugin.upload.instance",
			wantAlert: true, wantSev: "high",
		},
		{
			name: "plugin disable is high", action: "plugin.disable",
			wantAlert: true, wantSev: "high",
		},
		{
			name: "plugin uninstall is high", action: "plugin.uninstall",
			wantAlert: true, wantSev: "high",
		},
		{
			name: "plugin deployment preference is high", action: "plugin.deploy.preferences",
			wantAlert: true, wantSev: "high",
		},
		{
			name: "file upload into plugins dir is high", action: "file.write",
			detail:    map[string]any{"path": "/srv/server/plugins/Essentials.jar"},
			wantAlert: true, wantSev: "high",
		},
		{
			name: "file delete in plugins dir is high", action: "file.delete",
			detail:    map[string]any{"paths": []any{"plugins/a.jar", "plugins/b.jar"}},
			wantAlert: true, wantSev: "high",
		},
		{
			name: "unrelated file write is not an alert", action: "file.write",
			detail:    map[string]any{"path": "/srv/server/world/level.dat"},
			wantAlert: false,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			alert, severity := AuditAlertPolicy(testCase.action, testCase.detail, "normal")
			if alert != testCase.wantAlert {
				t.Fatalf("alert = %v, want %v", alert, testCase.wantAlert)
			}
			if alert && severity != testCase.wantSev {
				t.Fatalf("severity = %q, want %q", severity, testCase.wantSev)
			}
		})
	}
}
