package main

import (
	"strings"
	"testing"
)

const sampleDebug = `[debug] POST https://auth.itunes.apple.com/auth/v1/native/fast?guid=0011AABB22CC&appleId=me@icloud.com
request body: <plist><dict><key>appleId</key><string>me@icloud.com</string><key>password</key><string>Secret12.</string></dict></plist>
HTTP/1.1 200
<plist><dict>
<key>failureType</key>
<string></string>
<key>customerMessage</key>
<string>MZFinance.BadLogin.Configurator_message</string>
<key>passwordToken</key><string>AAAABBBBCCCCDDDDEEEEFFFFGGGGHHHH1234567890</string>
<key>dsPersonId</key><string>1234567890123</string>
<key>status</key><integer>-5000</integer>
<key>pings</key><array/>
</dict></plist>
POST https://buy.itunes.apple.com/WebObjects/MZFinance.woa/wa/authenticate
status code: 401
{"failureType":"-5000","customerMessage":"Your Apple ID or password was entered incorrectly.","dsid":"1234567890","ec":"7"}
`

func TestDebugDigestSafe(t *testing.T) {
	addSecret("Secret12.")
	defer dropSecret("Secret12.")
	lines := debugDigest(sampleDebug)
	all := mask(strings.Join(lines, "\n"))
	t.Log("\n" + all)
	for _, bad := range []string{"Secret12.", "me@icloud", "0011AABB22CC", "AAAABBBBCCCC", "1234567890", "guid=", "appleId=", "passwordToken", "dsid"} {
		if strings.Contains(all, bad) {
			t.Errorf("в выжимку попало %q", bad)
		}
	}
	for _, want := range []string{"https://auth.itunes.apple.com/auth/v1/native/fast", "ответ HTTP 200", "ответ HTTP 401", `failureType=""`, `failureType="-5000"`, "MZFinance.BadLogin.Configurator_message", `status="-5000"`, "incorrectly", `ec="7"`} {
		if !strings.Contains(all, want) {
			t.Errorf("в выжимке нет %q", want)
		}
	}
}

func TestDebugDigestEmpty(t *testing.T) {
	if l := debugDigest(""); len(l) != 0 {
		t.Fatal(l)
	}
}
