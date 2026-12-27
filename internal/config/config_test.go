package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		config  Config
		wantErr bool
		errMsg  string
	}{
		{
			name:    "empty config",
			config:  Config{},
			wantErr: true,
			errMsg:  "plex_token is required",
		},
		{
			name: "token only - no server",
			config: Config{
				PlexToken: "test-token",
			},
			wantErr: true,
			errMsg:  "at least one Plex server is required",
		},
		{
			name: "valid legacy config",
			config: Config{
				PlexURL:   "http://192.168.1.100:32400",
				PlexToken: "test-token",
			},
			wantErr: false,
		},
		{
			name: "valid multi-server config",
			config: Config{
				PlexToken: "test-token",
				Servers: []PlexServer{
					{Name: "Server1", URL: "http://192.168.1.100:32400", Enabled: true},
				},
			},
			wantErr: false,
		},
		{
			name: "invalid URL scheme",
			config: Config{
				PlexURL:   "ftp://192.168.1.100:32400",
				PlexToken: "test-token",
			},
			wantErr: true,
			errMsg:  "must use http or https",
		},
		{
			name: "invalid URL - no host",
			config: Config{
				PlexURL:   "http://",
				PlexToken: "test-token",
			},
			wantErr: true,
			errMsg:  "must include a host",
		},
		{
			name: "server without name",
			config: Config{
				PlexToken: "test-token",
				Servers: []PlexServer{
					{URL: "http://192.168.1.100:32400", Enabled: true},
				},
			},
			wantErr: true,
			errMsg:  "name is required",
		},
		{
			name: "server without URL",
			config: Config{
				PlexToken: "test-token",
				Servers: []PlexServer{
					{Name: "Server1", Enabled: true},
				},
			},
			wantErr: true,
			errMsg:  "URL is required",
		},
		{
			name: "https URL is valid",
			config: Config{
				PlexURL:   "https://plex.example.com",
				PlexToken: "test-token",
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.Validate()
			if tt.wantErr {
				if err == nil {
					t.Errorf("Validate() expected error containing %q, got nil", tt.errMsg)
					return
				}
				if tt.errMsg != "" && !contains(err.Error(), tt.errMsg) {
					t.Errorf("Validate() error = %q, want containing %q", err.Error(), tt.errMsg)
				}
			} else {
				if err != nil {
					t.Errorf("Validate() unexpected error: %v", err)
				}
			}
		})
	}
}

func TestMigrateLegacy(t *testing.T) {
	tests := []struct {
		name           string
		config         Config
		wantServers    int
		wantServerName string
	}{
		{
			name: "migrate legacy to servers",
			config: Config{
				PlexURL:   "http://192.168.1.100:32400",
				PlexToken: "test-token",
			},
			wantServers:    1,
			wantServerName: "Default Server",
		},
		{
			name: "no migration when servers exist",
			config: Config{
				PlexURL:   "http://old-url:32400",
				PlexToken: "test-token",
				Servers: []PlexServer{
					{Name: "Existing", URL: "http://new-url:32400", Enabled: true},
				},
			},
			wantServers:    1,
			wantServerName: "Existing",
		},
		{
			name: "no migration when no legacy URL",
			config: Config{
				PlexToken: "test-token",
			},
			wantServers: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := tt.config
			err := cfg.MigrateLegacy()
			if err != nil {
				t.Errorf("MigrateLegacy() unexpected error: %v", err)
				return
			}

			if len(cfg.Servers) != tt.wantServers {
				t.Errorf("MigrateLegacy() servers = %d, want %d", len(cfg.Servers), tt.wantServers)
			}

			if tt.wantServers > 0 && cfg.Servers[0].Name != tt.wantServerName {
				t.Errorf("MigrateLegacy() server name = %q, want %q", cfg.Servers[0].Name, tt.wantServerName)
			}
		})
	}
}

func TestGetEnabledServers(t *testing.T) {
	cfg := Config{
		Servers: []PlexServer{
			{Name: "Server1", URL: "http://s1:32400", Enabled: true},
			{Name: "Server2", URL: "http://s2:32400", Enabled: false},
			{Name: "Server3", URL: "http://s3:32400", Enabled: true},
		},
	}

	enabled := cfg.GetEnabledServers()
	if len(enabled) != 2 {
		t.Errorf("GetEnabledServers() = %d servers, want 2", len(enabled))
	}

	// Check that only enabled servers are returned
	for _, s := range enabled {
		if !s.Enabled {
			t.Errorf("GetEnabledServers() returned disabled server: %s", s.Name)
		}
	}
}

func TestSaveLoad(t *testing.T) {
	// Create a temporary directory for testing
	tmpDir, err := os.MkdirTemp("", "goplexcli-config-test")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	// Create config file directly in temp dir
	configPath := filepath.Join(tmpDir, "config.json")

	cfg := Config{
		PlexURL:      "http://192.168.1.100:32400",
		PlexToken:    "test-token-12345",
		PlexUsername: "testuser",
		Servers: []PlexServer{
			{Name: "TestServer", URL: "http://192.168.1.100:32400", Enabled: true},
		},
		MPVPath:    "/usr/bin/mpv",
		RclonePath: "/usr/bin/rclone",
		FzfPath:    "/usr/bin/fzf",
	}

	// Save to temp file
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatalf("Failed to marshal config: %v", err)
	}

	if err := os.WriteFile(configPath, data, 0600); err != nil {
		t.Fatalf("Failed to write config: %v", err)
	}

	// Read it back
	data, err = os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("Failed to read config: %v", err)
	}

	var loaded Config
	if err := json.Unmarshal(data, &loaded); err != nil {
		t.Fatalf("Failed to unmarshal config: %v", err)
	}

	// Verify fields
	if loaded.PlexURL != cfg.PlexURL {
		t.Errorf("PlexURL = %q, want %q", loaded.PlexURL, cfg.PlexURL)
	}
	if loaded.PlexToken != cfg.PlexToken {
		t.Errorf("PlexToken = %q, want %q", loaded.PlexToken, cfg.PlexToken)
	}
	if len(loaded.Servers) != 1 {
		t.Errorf("Servers count = %d, want 1", len(loaded.Servers))
	}
}

func TestResolveDownloadDir(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("UserHomeDir: %v", err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}

	tests := []struct {
		name     string
		cfg      Config
		override string
		want     string
	}{
		{
			name: "empty falls back to cwd",
			cfg:  Config{},
			want: cwd,
		},
		{
			name: "config download dir is used",
			cfg:  Config{DownloadDir: filepath.Join(home, "Movies")},
			want: filepath.Join(home, "Movies"),
		},
		{
			name:     "override beats config",
			cfg:      Config{DownloadDir: filepath.Join(home, "Movies")},
			override: filepath.Join(home, "Downloads"),
			want:     filepath.Join(home, "Downloads"),
		},
		{
			name: "tilde is expanded",
			cfg:  Config{DownloadDir: filepath.Join("~", "PlexDownloads")},
			want: filepath.Join(home, "PlexDownloads"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.cfg.ResolveDownloadDir(tt.override)
			if err != nil {
				t.Fatalf("ResolveDownloadDir() error = %v", err)
			}
			if got != tt.want {
				t.Errorf("ResolveDownloadDir() = %q, want %q", got, tt.want)
			}
		})
	}
}

// contains checks if s contains substr
func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(substr) == 0 ||
		(len(s) > 0 && len(substr) > 0 && findSubstring(s, substr)))
}

func findSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

func TestGetEnabledOutplayerTargets(t *testing.T) {
	cfg := Config{
		OutplayerTargets: []OutplayerTarget{
			{Name: "iPhone", URL: "http://192.168.0.34", Enabled: true},
			{Name: "iPad", URL: "http://192.168.0.35", Enabled: false},
			{Name: "AppleTV", URL: "http://192.168.0.36", Enabled: true},
		},
	}
	enabled := cfg.GetEnabledOutplayerTargets()
	if len(enabled) != 2 {
		t.Fatalf("got %d enabled targets, want 2", len(enabled))
	}
	if enabled[0].Name != "iPhone" || enabled[1].Name != "AppleTV" {
		t.Errorf("unexpected enabled targets: %+v", enabled)
	}

	if got := (&Config{}).GetEnabledOutplayerTargets(); len(got) != 0 {
		t.Errorf("empty config returned %d targets, want 0", len(got))
	}
}

func TestOutplayerTargetValidate(t *testing.T) {
	tests := []struct {
		name    string
		target  OutplayerTarget
		wantErr bool
	}{
		{"valid", OutplayerTarget{Name: "iPhone", URL: "http://192.168.0.34"}, false},
		{"valid https", OutplayerTarget{Name: "iPhone", URL: "https://phone.local"}, false},
		{"missing name", OutplayerTarget{URL: "http://192.168.0.34"}, true},
		{"missing url", OutplayerTarget{Name: "iPhone"}, true},
		{"bad scheme", OutplayerTarget{Name: "iPhone", URL: "ftp://192.168.0.34"}, true},
		{"no host", OutplayerTarget{Name: "iPhone", URL: "http://"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.target.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestTokenForServer(t *testing.T) {
	cfg := &Config{PlexToken: "account-token"}

	withToken := PlexServer{Name: "Shared", URL: "http://shared:32400", Token: "server-token"}
	if got := cfg.TokenForServer(withToken); got != "server-token" {
		t.Errorf("TokenForServer(with token) = %q, want %q", got, "server-token")
	}

	withoutToken := PlexServer{Name: "Legacy", URL: "http://legacy:32400"}
	if got := cfg.TokenForServer(withoutToken); got != "account-token" {
		t.Errorf("TokenForServer(without token) = %q, want %q", got, "account-token")
	}
}

func TestTokenForURL(t *testing.T) {
	cfg := &Config{
		PlexToken: "account-token",
		Servers: []PlexServer{
			{Name: "Shared", URL: "http://shared:32400/", Token: "server-token", Enabled: true},
			{Name: "Legacy", URL: "http://legacy:32400", Enabled: true},
		},
	}

	tests := []struct {
		name string
		url  string
		want string
	}{
		{"matching server with token", "http://shared:32400", "server-token"},
		{"trailing slash mismatch tolerated", "http://shared:32400/", "server-token"},
		{"matching server without token falls back", "http://legacy:32400", "account-token"},
		{"unknown URL falls back", "http://other:32400", "account-token"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cfg.TokenForURL(tt.url); got != tt.want {
				t.Errorf("TokenForURL(%q) = %q, want %q", tt.url, got, tt.want)
			}
		})
	}
}

func TestOutplayerTargetsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	// On darwin GetConfigDir ignores the vars above and uses $HOME/.config —
	// without this override, Save() clobbers the developer's real config.
	t.Setenv("HOME", dir)

	cfg := &Config{
		PlexToken: "tok",
		OutplayerTargets: []OutplayerTarget{
			{Name: "iPhone", URL: "http://192.168.0.34", Dir: "Movies", Enabled: true},
		},
	}
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(loaded.OutplayerTargets) != 1 {
		t.Fatalf("got %d targets after round-trip, want 1", len(loaded.OutplayerTargets))
	}
	got := loaded.OutplayerTargets[0]
	if got.Name != "iPhone" || got.URL != "http://192.168.0.34" || got.Dir != "Movies" || !got.Enabled {
		t.Errorf("round-trip mismatch: %+v", got)
	}
}

func TestGetEnabledWebDAVTargets(t *testing.T) {
	cfg := Config{
		WebDAVTargets: []WebDAVTarget{
			{Name: "office-nas", URL: "http://192.168.1.50:5005", Enabled: true},
			{Name: "backup", URL: "http://192.168.1.51:8080", Enabled: false},
			{Name: "media-box", URL: "https://media.local:443", Enabled: true},
		},
	}
	enabled := cfg.GetEnabledWebDAVTargets()
	if len(enabled) != 2 {
		t.Fatalf("got %d enabled targets, want 2", len(enabled))
	}
	if enabled[0].Name != "office-nas" || enabled[1].Name != "media-box" {
		t.Errorf("unexpected enabled targets: %+v", enabled)
	}

	if got := (&Config{}).GetEnabledWebDAVTargets(); len(got) != 0 {
		t.Errorf("empty config returned %d targets, want 0", len(got))
	}
}

func TestServerAndLibraryFallbackURLs(t *testing.T) {
	cfg := Config{
		PlexToken:          "acct",
		LibraryURL:         "http://192.168.1.50:47822",
		LibraryFallbackURL: "https://media.tailnet.ts.net:47822/",
		Servers: []PlexServer{
			{
				Name:        "Main",
				URL:         "http://192.168.1.50:32400/",
				FallbackURL: "https://plex.tailnet.ts.net:32400",
				Token:       "srv-tok",
				Enabled:     true,
			},
		},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() unexpected error: %v", err)
	}
	if got := cfg.TokenForURL("https://plex.tailnet.ts.net:32400"); got != "srv-tok" {
		t.Errorf("TokenForURL(fallback) = %q, want srv-tok", got)
	}
	if got := cfg.CandidateURLsFor("http://192.168.1.50:32400", "Main", false); len(got) != 2 || got[1] != "https://plex.tailnet.ts.net:32400" {
		t.Errorf("CandidateURLsFor(plex) = %v", got)
	}
	if got := cfg.CandidateURLsFor("http://192.168.1.50:47822", "TheVault", true); len(got) != 2 || got[1] != "https://media.tailnet.ts.net:47822" {
		t.Errorf("CandidateURLsFor(local) = %v", got)
	}

	bad := cfg
	bad.LibraryFallbackURL = "ftp://invalid"
	if err := bad.Validate(); err == nil {
		t.Errorf("expected error for invalid library_fallback_url")
	}
}

func TestWebDAVTargetValidate(t *testing.T) {
	tests := []struct {
		name    string
		target  WebDAVTarget
		wantErr bool
	}{
		{"valid", WebDAVTarget{Name: "nas", URL: "http://192.168.1.50:5005"}, false},
		{"valid https", WebDAVTarget{Name: "nas", URL: "https://nas.local:8443"}, false},
		{"valid anonymous", WebDAVTarget{Name: "nas", URL: "http://192.168.1.50:5005"}, false},
		{"missing name", WebDAVTarget{URL: "http://192.168.1.50:5005"}, true},
		{"missing url", WebDAVTarget{Name: "nas"}, true},
		{"bad scheme", WebDAVTarget{Name: "nas", URL: "ftp://192.168.1.50"}, true},
		{"no host", WebDAVTarget{Name: "nas", URL: "http://"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.target.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestWebDAVTargetsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	// On darwin GetConfigDir ignores the vars above and uses $HOME/.config —
	// without this override, Save() clobbers the developer's real config.
	t.Setenv("HOME", dir)

	cfg := &Config{
		PlexToken: "tok",
		WebDAVTargets: []WebDAVTarget{
			{
				Name: "office-nas", URL: "http://192.168.1.50:5005",
				User: "josh", Pass: "secret", Dir: "incoming",
				Vendor: "nextcloud", Enabled: true,
			},
		},
	}
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(loaded.WebDAVTargets) != 1 {
		t.Fatalf("got %d targets after round-trip, want 1", len(loaded.WebDAVTargets))
	}
	got := loaded.WebDAVTargets[0]
	if got.Name != "office-nas" || got.URL != "http://192.168.1.50:5005" ||
		got.User != "josh" || got.Pass != "secret" || got.Dir != "incoming" ||
		got.Vendor != "nextcloud" || !got.Enabled {
		t.Errorf("round-trip mismatch: %+v", got)
	}
}
