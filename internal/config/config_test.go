package config

import "testing"

func TestValidateStoreDriver(t *testing.T) {
	tests := []struct {
		name    string
		cfg     Config
		wantErr bool
	}{
		{"memory in development", Config{AppEnv: "development", StoreDriver: "memory"}, false},
		{"memory in production", Config{AppEnv: "production", StoreDriver: "memory"}, true},
		{"postgres in production", Config{AppEnv: "production", StoreDriver: "postgres", DatabaseURL: "postgres://x"}, false},
		{"postgres without url", Config{StoreDriver: "postgres"}, true},
		{"unknown driver", Config{StoreDriver: "sqlite"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.cfg.Validate(); (err != nil) != tt.wantErr {
				t.Errorf("Validate() = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestLoadDefaultsToMemoryStore(t *testing.T) {
	t.Setenv("STORE_DRIVER", "")
	if got := Load().StoreDriver; got != "memory" {
		t.Errorf("StoreDriver = %q, want memory", got)
	}
}
