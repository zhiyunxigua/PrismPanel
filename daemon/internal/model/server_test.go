package model

import (
	"path/filepath"
	"testing"
)

func TestMirrorInstances(t *testing.T) {
	cfg := ServerConfig{
		SchemaVersion: SchemaVersion, Type: "mirror", Platform: "paper", ServerID: "bedwars", Name: "BedWars",
		RootPath: filepath.Join(t.TempDir(), "bedwars"), ImageDirectory: "image", InstanceCount: 2,
		Ports:   []int{25571, 25572},
		Process: ProcessConfig{StartCommand: "java -jar server.jar nogui", StopCommand: "stop", StopTimeoutSeconds: 30},
		Console: ConsoleConfig{Encoding: "utf-8"},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	instances := cfg.Instances()
	if len(instances) != 2 || instances[0].InstanceID != "bedwars_1" || instances[1].Port != 25572 {
		t.Fatalf("unexpected derived instances: %#v", instances)
	}
}

func TestMissingStartCommandIsRejected(t *testing.T) {
	cfg := ServerConfig{
		SchemaVersion: SchemaVersion, Type: "standalone", ServerID: "legacy", Name: "Legacy",
		Workspace: t.TempDir(), Port: 25565,
		Process: ProcessConfig{StopCommand: "stop", StopTimeoutSeconds: 30},
		Console: ConsoleConfig{Encoding: "utf-8"},
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected configuration without start_command to be rejected")
	}
}

func TestConsoleEncodingNormalization(t *testing.T) {
	for input, expected := range map[string]string{
		"": "utf-8", "UTF8": "utf-8", "UTF-8": "utf-8", "GBK": "gbk",
	} {
		cfg := ServerConfig{Console: ConsoleConfig{Encoding: input}}
		cfg.Normalize()
		if cfg.Console.Encoding != expected {
			t.Fatalf("normalize %q: expected %q, got %q", input, expected, cfg.Console.Encoding)
		}
	}
}

func TestUnsupportedConsoleEncodingIsRejected(t *testing.T) {
	cfg := ServerConfig{
		SchemaVersion: SchemaVersion, Type: "standalone", ServerID: "invalid-encoding", Name: "Invalid",
		Workspace: t.TempDir(), Port: 25565,
		Process: ProcessConfig{StartCommand: "java -jar server.jar", StopCommand: "stop", StopTimeoutSeconds: 30},
		Console: ConsoleConfig{Encoding: "big5"},
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected unsupported console encoding to be rejected")
	}
}

func TestLobbyFlagCannotBeSetOnProxy(t *testing.T) {
	cfg := ServerConfig{
		SchemaVersion: SchemaVersion, Type: "standalone", Platform: "velocity", ServerID: "proxy",
		Name: "Proxy", IsLobby: true, Workspace: t.TempDir(), Port: 25577,
		Process: ProcessConfig{StartCommand: "java -jar velocity.jar", StopCommand: "end", StopTimeoutSeconds: 30},
		Console: ConsoleConfig{Encoding: "utf-8"},
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected proxy server marked as lobby to be rejected")
	}
}

func TestLobbyFlagIsInheritedByInstances(t *testing.T) {
	standalone := ServerConfig{
		SchemaVersion: SchemaVersion, Type: "standalone", Platform: "paper", ServerID: "lobby",
		Name: "Lobby", IsLobby: true, Workspace: t.TempDir(), Port: 25565,
		Process: ProcessConfig{StartCommand: "java -jar server.jar", StopCommand: "stop", StopTimeoutSeconds: 30},
		Console: ConsoleConfig{Encoding: "utf-8"},
	}
	instances := standalone.Instances()
	if len(instances) != 1 || !instances[0].IsLobby {
		t.Fatalf("standalone lobby flag was not inherited: %#v", instances)
	}
	mirror := ServerConfig{
		SchemaVersion: SchemaVersion, Type: "mirror", Platform: "paper", ServerID: "lobby",
		Name: "Lobby", IsLobby: true, RootPath: t.TempDir(), ImageDirectory: "image", InstanceCount: 2,
		Ports:   []int{25571, 25572},
		Process: ProcessConfig{StartCommand: "java -jar server.jar", StopCommand: "stop", StopTimeoutSeconds: 30},
		Console: ConsoleConfig{Encoding: "utf-8"},
	}
	for _, instance := range mirror.Instances() {
		if !instance.IsLobby {
			t.Fatalf("mirror lobby flag was not inherited: %#v", instance)
		}
	}
}
