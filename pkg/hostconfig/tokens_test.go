package hostconfig

import "testing"

func TestTokenMaxLifetime(t *testing.T) {
	const key = "APP2IT_TOKEN_MAX_LIFETIME"
	have := Config{ControlPlane: {key: "720h"}}
	for _, c := range []struct {
		existing Config
		option   string
		want     string
		refused  bool
	}{
		{nil, "", "", false},
		{have, "", "720h", false},
		{have, "2160h", "2160h", false},
		{have, "none", "", false},
		{nil, "1h", "", true},
		{nil, "9000h", "", true},
		{nil, "30 days", "", true},
	} {
		cp := map[string]string{}
		err := setTokenLifetime(cp, c.existing, Options{TokenMaxLifetime: c.option})
		if (err != nil) != c.refused || cp[key] != c.want {
			t.Errorf("%q over %v: %q, %v", c.option, c.existing, cp[key], err)
		}
	}
}
