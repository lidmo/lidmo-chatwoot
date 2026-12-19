package main

import "testing"

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func goodArgs() []string {
	return []string{
		"-chatwoot-base-url", "https://chat.example.com",
		"-account-id", "7",
		"-inbox-name", "WhatsApp",
		"-lidmo-base-url", "https://api.lidmo.example",
		"-asset-from", "123456",
		"-public-base-url", "https://bridge.example.com",
	}
}

func goodEnv() func(string) string {
	return envOf(map[string]string{"CHATWOOT_API_TOKEN": "tok", "LIDMO_API_KEY": "key"})
}

func replace(args []string, flag, val string) []string {
	out := append([]string(nil), args...)
	for i := 0; i < len(out)-1; i++ {
		if out[i] == flag {
			out[i+1] = val
		}
	}
	return out
}

func TestParseProvisionArgs_RejectsNonHTTPS(t *testing.T) {
	for _, f := range []string{"-chatwoot-base-url", "-lidmo-base-url", "-public-base-url"} {
		if _, err := parseProvisionArgs(replace(goodArgs(), f, "http://x.example.com"), goodEnv()); err == nil {
			t.Errorf("%s: expected error for http URL", f)
		}
	}
}

func TestParseProvisionArgs_RejectsZeroAccountID(t *testing.T) {
	if _, err := parseProvisionArgs(replace(goodArgs(), "-account-id", "0"), goodEnv()); err == nil {
		t.Fatal("expected error for account id 0")
	}
}

func TestParseProvisionArgs_ReadsTokenFromEnvOnly(t *testing.T) {
	in, err := parseProvisionArgs(goodArgs(), goodEnv())
	if err != nil || in.AdminToken != "tok" {
		t.Fatalf("env token: %+v %v", in, err)
	}
	if _, err := parseProvisionArgs(goodArgs(), envOf(map[string]string{"LIDMO_API_KEY": "key"})); err == nil {
		t.Fatal("expected error without CHATWOOT_API_TOKEN")
	}
	if _, err := parseProvisionArgs(append(goodArgs(), "-token", "x"), envOf(nil)); err == nil {
		t.Fatal("token flag must not exist / be accepted")
	}
}

func TestParseProvisionArgs_HappyPath(t *testing.T) {
	in, err := parseProvisionArgs(goodArgs(), goodEnv())
	if err != nil {
		t.Fatal(err)
	}
	if in.ChatwootBaseURL != "https://chat.example.com" || in.AccountID != 7 || in.InboxName != "WhatsApp" ||
		in.LidmoBaseURL != "https://api.lidmo.example" || in.AssetFrom != "123456" ||
		in.PublicBaseURL != "https://bridge.example.com" || in.LidmoAPIKey != "key" || in.EnvOut != "lidmo-chatwoot.provision.env" {
		t.Fatalf("unexpected: %+v", in)
	}
}
