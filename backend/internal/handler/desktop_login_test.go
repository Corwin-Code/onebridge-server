package handler

import (
	"github.com/Wei-Shaw/sub2api/internal/service"
	"testing"
)

func TestDesktopPKCERFC7636AndTransaction(t *testing.T) {
	const verifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	tx := desktopTransaction{Start: desktopStart{Provider: "github", Redirect: desktopRedirect, State: "fixture", Method: "S256", Challenge: "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"}, Identity: &service.EmailOAuthIdentityInput{EmailVerified: true}}
	in := desktopExchange{Provider: "github", Redirect: desktopRedirect, State: "fixture", Verifier: verifier}
	if !tx.matches(in) {
		t.Fatal("known S256 vector rejected")
	}
	for _, change := range []func(*desktopExchange){func(x *desktopExchange) { x.Provider = "google" }, func(x *desktopExchange) { x.State = "old" }, func(x *desktopExchange) { x.Redirect += "/" }, func(x *desktopExchange) { x.Verifier = "short" }, func(x *desktopExchange) { x.Verifier += "x" }} {
		other := in
		change(&other)
		if tx.matches(other) {
			t.Fatal("accepted mismatched desktop transaction")
		}
	}
	tx.Identity.EmailVerified = false
	if tx.matches(in) {
		t.Fatal("unverified identity accepted")
	}
}
func TestDesktopNormalizedMailboxAndCode(t *testing.T) {
	if email, ok := desktopMailbox(" Person@Example.Test "); !ok || email != "person@example.test" {
		t.Fatal(email)
	}
	for _, s := range []string{"", "A <a@example.test>", "a@example.test\r\nb@example.test", "a@example.test,other@example.test"} {
		if _, ok := desktopMailbox(s); ok {
			t.Fatal("accepted multiple/address display input")
		}
	}
	if !validEmailCode.MatchString("001234") || validEmailCode.MatchString("１２３４５６") {
		t.Fatal("six ASCII digits required")
	}
}
