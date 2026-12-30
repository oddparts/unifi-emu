package herder

import (
	"strings"
	"testing"
)

func TestLogLinesArePrefixedWithTheRequestIndexSet(t *testing.T) {
	var out strings.Builder
	sink := newLogSink(&out, newRedactor(RuntimeConfig{}))
	sink.stream("0,1,2", strings.NewReader("booting\nfleet ready\n"))
	want := "[0,1,2] booting\n[0,1,2] fleet ready\n"
	if out.String() != want {
		t.Fatalf("stderr = %q, want %q", out.String(), want)
	}
}

// A container that dies mid-line still has something to say, so the partial
// line is emitted rather than held back waiting for a newline that never
// arrives.
func TestTrailingPartialLineIsStillEmitted(t *testing.T) {
	var out strings.Builder
	sink := newLogSink(&out, newRedactor(RuntimeConfig{}))
	sink.stream("1", strings.NewReader("panic: nil map"))
	if out.String() != "[1] panic: nil map\n" {
		t.Fatalf("stderr = %q", out.String())
	}
}

// Docker logs are opaque byte streams: invalid UTF-8 must pass through, not
// break the copy or get replaced.
func TestNonUTF8OutputIsCopiedThrough(t *testing.T) {
	var out strings.Builder
	sink := newLogSink(&out, newRedactor(RuntimeConfig{}))
	sink.stream("0", strings.NewReader("raw \xff\xfe bytes\n"))
	if !strings.Contains(out.String(), "\xff\xfe") {
		t.Fatalf("stderr = %q, want the raw bytes preserved", out.String())
	}
}

func TestCarriageReturnsAreTrimmedWithTheNewline(t *testing.T) {
	var out strings.Builder
	sink := newLogSink(&out, newRedactor(RuntimeConfig{}))
	sink.stream("0", strings.NewReader("windows line\r\n"))
	if out.String() != "[0] windows line\n" {
		t.Fatalf("stderr = %q", out.String())
	}
}

// Operators need device logs to debug a runtime that will not start, but a
// public job must not learn which image produced them.
func TestDeviceLogsAreRedacted(t *testing.T) {
	cfg := RuntimeConfig{Version: 1, Models: map[string]ModelRuntime{
		"UXGENT": {Image: "forge.example/emu/uxgent@" + testDigest},
	}}
	var out strings.Builder
	sink := newLogSink(&out, newRedactor(cfg))
	sink.stream("1", strings.NewReader("pulled forge.example/emu/uxgent@"+testDigest+" ok\n"))
	if strings.Contains(out.String(), "forge.example") {
		t.Fatalf("stderr leaks the runtime reference: %q", out.String())
	}
	if !strings.Contains(out.String(), redactedRuntime) {
		t.Fatalf("stderr = %q, want the placeholder", out.String())
	}
}

func TestDeviceLogsScrubAuthkeyAndSecrets(t *testing.T) {
	var out strings.Builder
	sink := newLogSink(&out, newRedactor(RuntimeConfig{}))
	sink.stream("0", strings.NewReader(
		"mgmt_cfg: \"cfgversion=abc123\\nauthkey=4c36cd132e0a811601a3e0ca5793b677\\n\"\n"+
			"state={\"authkey\":\"aa03d5cfcc0d08eaf66e1cb798b07522\",\"adopted\":true}\n"+
			"escaped=\"{\\\"authkey\\\":\\\"esc12345secret\\\"}\"\n"+
			"wireless.1.passphrase='my single secret' psk=\"a\\\"bsecret\" token=tok999 credential=cred888\n"+
			"[info ] authkey: d00dfeed0c77c57eb5f2690775c712aa\n",
	))
	got := out.String()
	for _, secret := range []string{"4c36cd132e0a811601a3e0ca5793b677", "aa03d5cfcc0d08eaf66e1cb798b07522", "esc12345secret", "my single secret", "bsecret", "tok999", "cred888", "d00dfeed"} {
		if strings.Contains(got, secret) {
			t.Fatalf("stderr leaked secret %q: %s", secret, got)
		}
	}
	for _, keep := range []string{"cfgversion=abc123", "\"adopted\":true", "authkey=[REDACTED]"} {
		if !strings.Contains(got, keep) {
			t.Fatalf("stderr missing %q: %s", keep, got)
		}
	}
}

// Spacing and unquoted values vary between runtimes; none may leave a part
// of the secret behind.
func TestDeviceLogsScrubSpacedAndUnquotedSecrets(t *testing.T) {
	for _, line := range []string{
		"authkey:  s3ntinel",
		"authkey:\ts3ntinel",
		"authkey:s3ntinel",
		"psk= two s3ntinel",
		"passphrase: two s3ntinel",
		"wpa.psk=two s3ntinel",
		"password: \"unterminated s3ntinel",
	} {
		var out strings.Builder
		newLogSink(&out, newRedactor(RuntimeConfig{})).stream("0", strings.NewReader(line+"\n"))
		if got := out.String(); strings.Contains(got, "s3ntinel") || !strings.Contains(got, redactedSecret) {
			t.Errorf("%q came out as %q", line, got)
		}
	}
}

// Two containers writing at once must not tear each other's lines apart.
func TestConcurrentDeviceOutputIsSerialized(t *testing.T) {
	var out strings.Builder
	sink := newLogSink(&out, newRedactor(RuntimeConfig{}))
	done := make(chan struct{}, 2)
	for _, prefix := range []string{"0", "1"} {
		go func() {
			defer func() { done <- struct{}{} }()
			sink.stream(prefix, strings.NewReader(strings.Repeat("line\n", 200)))
		}()
	}
	<-done
	<-done
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line != "[0] line" && line != "[1] line" {
			t.Fatalf("torn line %q", line)
		}
	}
}
