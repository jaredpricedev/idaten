package integrations

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// Fixtures follow what each tool sends on the wire.
const alertmanagerFiring = `{"version":"4","groupKey":"{}:{alertname=\"KubePodCrashLooping\"}","truncatedAlerts":0,"status":"firing","receiver":"muster",
"groupLabels":{"alertname":"KubePodCrashLooping"},"commonLabels":{"alertname":"KubePodCrashLooping","namespace":"payments","severity":"critical"},"commonAnnotations":{},
"externalURL":"http://alertmanager:9093","alerts":[{"status":"firing","labels":{"alertname":"KubePodCrashLooping","namespace":"payments","pod":"api-7f9","severity":"critical"},
"annotations":{"summary":"Pod is crash looping","description":"Restarted 7 times","runbook_url":"https://runbooks.example/crash"},"startsAt":"2026-12-28T10:00:00Z","endsAt":"0001-01-01T00:00:00Z",
"generatorURL":"http://prom/graph?g0=x","fingerprint":"a1b2"}]}`

const grafanaFiring = `{"receiver":"muster","status":"firing","orgId":1,"alerts":[{"status":"firing","labels":{"alertname":"High latency","grafana_folder":"SRE"},
"annotations":{"summary":"p99 above 2s"},"startsAt":"2026-12-28T10:00:00Z","endsAt":"0001-01-01T00:00:00Z","generatorURL":"https://grafana/alerting/1","fingerprint":"ff","silenceURL":"https://grafana/silence",
"dashboardURL":"","panelURL":"","valueString":"[ var='A' value=2.4 ]"}],"groupLabels":{"alertname":"High latency"},"commonLabels":{"alertname":"High latency"},"commonAnnotations":{},
"externalURL":"https://grafana/","version":"1","groupKey":"{}:{alertname=\"High latency\"}","title":"[FIRING:1] High latency","state":"alerting","message":"..."}`

const fluxError = `{"involvedObject":{"kind":"Kustomization","namespace":"flux-system","name":"apps","uid":"u1","apiVersion":"kustomize.toolkit.fluxcd.io/v1"},
"severity":"error","timestamp":"2026-12-28T10:00:00Z","message":"kustomization path not found","reason":"ArtifactFailed",
"metadata":{"kustomize.toolkit.fluxcd.io/revision":"main@sha1:abc"},"reportingController":"kustomize-controller","reportingInstance":"k-1"}`

const gitlabPush = `{"username":"GitLab","icon_url":"https://gitlab/logo.png","channel":"ops","text":"","attachments":[{"title":"Pipeline #12 failed","title_link":"https://gitlab/p/12",
"text":"<https://gitlab/sam|sam> pushed to <https://gitlab/main|main>","color":"danger","fields":[{"title":"Duration","value":42,"short":"true"}]}]}`

const gatus = `{"text":"","username":"gatus","icon_url":"https://gatus/logo.png","attachments":[{"title":":helmet_with_white_cross: Gatus","fallback":"Gatus - An alert for *api* has been triggered",
"text":"An alert for *api* has been triggered due to having failed 3 time(s) in a row","short":false,"color":"#DD0000","fields":[{"title":"Condition results","value":":x: - [STATUS] == 200","short":false}]}]}`

func parse(t *testing.T, ct, body string) *incoming {
	t.Helper()
	in, err := parsePayload(ct, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func TestPayloadsFromRealTools(t *testing.T) {
	am := parse(t, "application/json", alertmanagerFiring)
	a := am.Attachments[0]
	if am.Key == "" || am.Resolved || a.Title != "[FIRING 1] KubePodCrashLooping" || a.Color != "#d32f2f" ||
		!strings.Contains(a.Text, "Pod is crash looping** (pod=api-7f9)") || !strings.Contains(a.Text, "[Runbook](https://runbooks.example/crash)") {
		t.Errorf("alertmanager: %+v", a)
	}
	res := parse(t, "application/json", strings.ReplaceAll(alertmanagerFiring, `"status":"firing"`, `"status":"resolved"`))
	if !res.Resolved || res.Key != am.Key || !strings.HasPrefix(res.Attachments[0].Title, "[RESOLVED]") {
		t.Errorf("resolved: %+v", res)
	}
	if g := parse(t, "application/json", grafanaFiring); g.Username != "Grafana" || !strings.HasPrefix(g.Key, "grafana:") || !strings.Contains(g.Attachments[0].Text, "value=2.4") {
		t.Errorf("grafana: %+v", g)
	}
	f := parse(t, "application/json", fluxError)
	if f.Resolved || f.Key != "flux:Kustomization flux-system/apps" || f.Attachments[0].Fields[0].Title != "revision" {
		t.Errorf("flux: %+v", f)
	}
	gl := parse(t, "application/json", gitlabPush)
	if x := gl.Attachments[0]; gl.Channel != "ops" || x.Color != "#d32f2f" || x.Fields[0].Value != "42" || !x.Fields[0].Short || x.Text != "[sam](https://gitlab/sam) pushed to [main](https://gitlab/main)" {
		t.Errorf("gitlab: %+v", x)
	}
	if x := parse(t, "application/json", gatus); len(x.Attachments[0].Fields) != 1 || x.Username != "gatus" {
		t.Errorf("gatus: %+v", x)
	}
	form := parse(t, "application/x-www-form-urlencoded", `payload=%7B%22text%22%3A%22hi+%3C%21channel%3E%22%2C%22priority%22%3A%7B%22priority%22%3A%22urgent%22%7D%7D`)
	if form.Text != "hi @channel" || form.Priority != "urgent" {
		t.Errorf("form: %+v", form)
	}
	for _, bad := range []string{"", "not json", "{}", `{"text":"  "}`} {
		if _, err := parsePayload("application/json", []byte(bad)); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestSplitLongText(t *testing.T) {
	text := "intro\n```\n" + strings.Repeat("log line é\n", 4000) + "```\n" + strings.Repeat("x", 40000)
	parts := split(text, maxText)
	if len(parts) < 4 {
		t.Fatalf("%d parts", len(parts))
	}
	var lines, xs int
	for i, p := range parts {
		if n := utf8.RuneCountInString(p); n > maxText {
			t.Fatalf("part %d is %d characters", i, n)
		}
		if strings.Count(p, "```")%2 != 0 {
			t.Errorf("part %d has an unclosed code block", i)
		}
		lines += strings.Count(p, "log line é")
		xs += strings.Count(p, "x")
	}
	if lines != 4000 || xs != 40000 {
		t.Errorf("lost text: %d lines, %d x", lines, xs)
	}
}

func TestParseWhen(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip(err)
	}
	now := time.Date(2026, 12, 28, 16, 0, 0, 0, ny) // a Monday
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, 28+d, h, m, 0, 0, ny) }
	for in, want := range map[string]struct {
		at   time.Time
		rest string
	}{
		"check backup in 20 minutes":      {at(0, 16, 20), "check backup"},
		"in an hour stretch":              {at(0, 17, 0), "stretch"},
		"standup tomorrow at 9am":         {at(1, 9, 0), "standup"},
		"me to file report friday 14:00":  {at(4, 14, 0), "me to file report"},
		"monday review":                   {at(7, 9, 0), "review"},
		"call mum at 9":                   {at(1, 9, 0), "call mum"},
		"call at 5:30pm":                  {at(0, 17, 30), "call"},
		"about friday release in 2 hours": {at(0, 18, 0), "about friday release"},
		"deploy at noon tomorrow":         {at(1, 12, 0), "deploy"},
	} {
		got, rest, ok := parseWhen(in, now)
		if !ok || !got.Equal(want.at) || rest != want.rest {
			t.Errorf("%q: %v %q %v, want %v %q", in, got, rest, ok, want.at, want.rest)
		}
	}
	for _, in := range []string{"no time here", "today at 9am standup", "at 25:00 x"} {
		if got, _, ok := parseWhen(in, now); ok {
			t.Errorf("%q gave %v", in, got)
		}
	}
}

func TestCiteDropsUnknownRefs(t *testing.T) {
	lines := []line{{id: [16]byte{1}}, {id: [16]byte{2}}}
	text, src := cite("Decided [2]. Also [9] and [1, 2].", lines)
	if text != "Decided [1]. Also  and [2][1]." || len(src) != 2 || src[0] != lines[1].id {
		t.Errorf("%q %v", text, src)
	}
}
