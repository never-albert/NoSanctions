package main

import "testing"

func TestFriendlyHintsRussianForKnownErrors(t *testing.T) {
	cases := map[string]string{
		"Login error: failed to initialize SAP signer: curl: SSL connect error":                           "защищённо соединиться",
		"ERROR: Could not connect to lockdownd: Invalid HostID (-21)":                                     "не доверяет",
		"MismatchedApplicationIdentifierEntitlement":                                                      "подписанное по-другому",
		"WARNING: could not locate iTunesMetadata.plist in archive!":                                      "повреждён",
		"Search error: search request failed: 403":                                                        "без запятых",
		"Purchase error: item is temporarily unavailable":                                                 "Мои покупки",
		"Download error: invalid response: empty songList":                                                "Мои покупки",
		"Purchase error: Account Not In This Store":                                                       "Мои покупки",
		"Download error: Download failed after retries: Failed writing received data to disk/application": "антивирус",
		"Login error: HTTP request failed: SSL peer certificate or SSH remote key was not OK":             "защищённо соединиться",
		"x: /lib/libc.so.6: version `GLIBC_2.43' not found":                                               "слишком старые",
	}
	for raw, want := range cases {
		got := friendlyOr(raw)
		if got == "" || !containsStr(got, want) {
			t.Errorf("%q: подсказка %q не содержит %q", raw, got, want)
		}
	}
}

func TestFriendlyOrGenericForUnknownEnglish(t *testing.T) {
	if h := friendlyOr("some weird unknown failure xyz"); !containsStr(h, "Что-то пошло не так") {
		t.Fatalf("для незнакомой английской ошибки нужна общая подсказка, получили %q", h)
	}
	if h := friendlyOr("Вход прервался — нажми «Войти заново»."); h != "" {
		t.Fatalf("русскую ошибку не дополняем, получили %q", h)
	}
}

func containsStr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestWithHintNoEnglishLeak(t *testing.T) {
	for _, raw := range []string{"Purchase error: purchase not available", "some weird failure xyz"} {
		got := withHint(raw)
		if containsStr(got, "Технически") || containsStr(got, raw) {
			t.Errorf("%q: в тексте для человека остался английский: %q", raw, got)
		}
	}
}

func TestRegionHints(t *testing.T) {
	for raw, want := range map[string]string{
		"Purchase error: Sign-In Required": "«Выйти»",
		"Error: license is required":       "Мои покупки",
	} {
		if h := friendlyOr(raw); !containsStr(h, want) {
			t.Errorf("%q: %q не содержит %q", raw, h, want)
		}
	}
}
