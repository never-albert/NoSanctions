package main

import "testing"

func TestAppleFailure(t *testing.T) {
	ft, cm := appleFailure(`<key>failureType</key>
	<string>-5000</string>
	<key>customerMessage</key><string>Your Apple ID or password was entered incorrectly.</string>`)
	if ft != "-5000" || cm == "" {
		t.Fatal(ft, cm)
	}
	ft, cm = appleFailure(`{"failureType":"","customerMessage":"MZFinance.BadLogin.Configurator_message"}`)
	if ft != "" || cm != "MZFinance.BadLogin.Configurator_message" {
		t.Fatal(ft, cm)
	}
}

func TestLoginSuccessLineRecognized(t *testing.T) {
	// вход по алиасу: ipatool вернул основной адрес аккаунта и success=true
	out := "23:24:04 INF email=l***@gmail.com name=Имя storefront=AM success=true"
	if !reLoginSuccess.MatchString(out) {
		t.Fatal("строка об успешном входе не распознана")
	}
	if reLoginSuccess.MatchString("ERROR: bad login") {
		t.Fatal("ошибка не должна считаться успешным входом")
	}
}
