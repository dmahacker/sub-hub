package stats

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	clientProcess = "679acdbc-3e63-4f89-a82c-2710a2295010"
	emptyWindow   = `{"version":1,"process":"` + clientProcess + `","earliest":0,"latest":0,"gap":"","more":false,"minutes":[]}`
	clientLabels  = `{"origin":1,"marker":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","sourceIP":"127.0.0.1","host":"","rule":"NETWORK","rulePayload":"","chain":["DIRECT","ProbeTCP"],"terminalType":"Direct","groupTypes":["Selector"]}`
	clientRow     = `{"labels":` + clientLabels + `,"observed":2,"reason":"","upload":3,"download":5}`
	clientUnsafe  = `{"labels":{},"observed":0,"reason":"unsafe","upload":1,"download":0}`
	clientFirst   = `{"seq":1,"from":"2026-12-27T00:00:43.123456789Z","to":"2026-12-27T00:01:00Z","coveredMs":16876,"gap":"","upload":3,"download":5,"rows":[` + clientRow + `]}`
	clientSecond  = `{"seq":2,"from":"2026-12-27T00:01:00Z","to":"2026-12-27T00:02:00Z","coveredMs":60000,"gap":"","upload":0,"download":0,"rows":[]}`
	clientThird   = `{"seq":3,"from":"2026-12-27T00:02:00Z","to":"2026-12-27T00:03:00Z","coveredMs":60000,"gap":"","upload":1,"download":0,"rows":[` + clientUnsafe + `]}`
)

func clientWindow(first, last uint64, gap string, more bool, minutes ...string) string {
	return fmt.Sprintf(`{"version":1,"process":"%s","earliest":%d,"latest":%d,"gap":%q,"more":%t,"minutes":[%s]}`,
		clientProcess, first, last, gap, more, strings.Join(minutes, ","))
}

func TestNativeClientPagination(t *testing.T) {
	responses := map[string]string{
		"/traffic/minutes": emptyWindow,
		"/traffic/minutes?process=" + clientProcess + "&after=0": clientWindow(1, 3, "", true, clientFirst, clientSecond),
		"/traffic/minutes?process=" + clientProcess + "&after=2": clientWindow(1, 3, "", false, clientThird),
		"/traffic/minutes?process=" + clientProcess + "&after=3": clientWindow(1, 3, "", false),
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer test" || responses[r.RequestURI] == "" {
			t.Error("expected authenticated minute GET with exact cursor")
		}
		io.WriteString(w, responses[r.RequestURI])
	}))
	defer s.Close()
	c := controllerClient(t, s.URL, "test")
	ctx := t.Context()
	p, err := c.Minutes(ctx, nativeCursor{})
	if err != nil || p.Next != (nativeCursor{Process: clientProcess}) || p.More || p.Minutes == nil || len(p.Minutes) != 0 {
		t.Fatalf("empty window: %+v, %v", p, err)
	}
	p, err = c.Minutes(ctx, p.Next)
	end := time.Date(2026, 12, 27, 0, 2, 0, 0, time.UTC)
	if err != nil || p.Process != clientProcess || !p.More || len(p.Minutes) != 2 || p.Next != (nativeCursor{clientProcess, 2, 3, end}) || p.Minutes[1].Rows == nil || len(p.Minutes[1].Rows) != 0 {
		t.Fatalf("first page: %+v, %v", p, err)
	}
	want := nativeRow{nativeLabels{1, strings.Repeat("a", 32), "127.0.0.1", "", "NETWORK", "", "Direct", []string{"DIRECT", "ProbeTCP"}, []string{"Selector"}}, 2, "", 3, 5}
	if m := p.Minutes[0]; m.Seq != 1 || m.CoveredMs != 16876 || m.From.Nanosecond() != 123456789 || !reflect.DeepEqual(m.Rows, []nativeRow{want}) {
		t.Fatalf("first minute: %+v", m)
	}
	p, err = c.Minutes(ctx, p.Next)
	if err != nil || p.More || p.Next != (nativeCursor{clientProcess, 3, 3, end.Add(time.Minute)}) || len(p.Minutes) != 1 || p.Minutes[0].Rows[0].Reason != "unsafe" {
		t.Fatalf("second page: %+v, %v", p, err)
	}
	if idle, err := c.Minutes(ctx, p.Next); err != nil || idle.Next != p.Next || len(idle.Minutes) != 0 {
		t.Fatalf("idle: %+v, %v", idle, err)
	}
}

func checkClientPage(t *testing.T, cur nativeCursor, body string, want error) nativePage {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) }))
	defer s.Close()
	p, err := controllerClient(t, s.URL, "test").Minutes(t.Context(), cur)
	if err != want || err != nil && !reflect.DeepEqual(p, nativePage{}) {
		t.Fatalf("got page %+v, err %v; want %v", p, err, want)
	}
	return p
}

func TestNativeClientGaps(t *testing.T) {
	cur := nativeCursor{clientProcess, 2, 3, time.Date(2026, 12, 27, 0, 1, 0, 0, time.UTC)}
	clock := strings.NewReplacer(`"gap":""`, `"gap":"clock"`, "00:03:00Z", "00:02:00Z", "60000", "0").Replace(clientThird)
	p := checkClientPage(t, cur, clientWindow(1, 3, "clock", false, clock), nil)
	if p.Gap != "clock" || p.Minutes[0].Gap != "clock" || p.Minutes[0].Upload != 1 || !p.Next.To.Equal(cur.To.Add(time.Minute)) {
		t.Fatalf("zero-duration clock fragment lost: %+v", p)
	}
	expired := strings.Replace(clientThird, `"seq":3`, `"seq":5`, 1)
	p = checkClientPage(t, cur, clientWindow(5, 14, "expired", true, expired), nil)
	if p.Next.After != 5 || p.Gap != "expired" {
		t.Fatalf("expired: %+v", p)
	}
	// A previous empty poll still identifies this process for expiration.
	checkClientPage(t, nativeCursor{Process: clientProcess}, clientWindow(5, 14, "expired", true, expired), nil)
	checkClientPage(t, nativeCursor{}, clientWindow(5, 14, "", true, expired), nil)
	cur.Process = "679acdbc-3e63-4f89-b82c-2710a2295010"
	p = checkClientPage(t, cur, clientWindow(0, 0, "restart", false), nil)
	if p.Next != (nativeCursor{Process: clientProcess}) || p.Gap != "restart" {
		t.Fatalf("restart: %+v", p)
	}
	checkClientPage(t, cur, clientWindow(1, 1, "restart", false, strings.Replace(clock, `"seq":3`, `"seq":1`, 1)), nil)
	checkClientPage(t, cur, emptyWindow, ErrInvalidPage)
}

func TestNativeClientInvalidPage(t *testing.T) {
	cur := nativeCursor{clientProcess, 2, 3, time.Date(2026, 12, 27, 0, 2, 0, 0, time.UTC)}
	for name, body := range map[string]string{
		"regression":      clientWindow(1, 2, "", false),
		"empty backlog":   clientWindow(1, 3, "", true),
		"wrong window":    clientWindow(2, 3, "", false, clientThird),
		"wrong more":      clientWindow(1, 3, "", true, clientThird),
		"wrong gap":       clientWindow(1, 3, "clock", false, clientThird),
		"skipped seq":     clientWindow(1, 4, "", true, clientSecond),
		"unmarked expiry": clientWindow(4, 13, "", true, strings.Replace(clientThird, `"seq":3`, `"seq":4`, 1)),
		"cross page jump": clientWindow(1, 3, "", false, strings.Replace(clientSecond, `"seq":2`, `"seq":3`, 1)),
	} {
		t.Run(name, func(t *testing.T) { checkClientPage(t, cur, body, ErrInvalidPage) })
	}
	checkClientPage(t, nativeCursor{}, clientWindow(1, 3, "", false, clientFirst, clientSecond, clientThird), ErrInvalidPage)
	checkClientPage(t, nativeCursor{}, clientWindow(1, 1, "", false), ErrInvalidPage)
	checkClientPage(t, nativeCursor{}, clientWindow(1, 2, "", false, clientFirst, strings.Replace(clientThird, `"seq":3`, `"seq":2`, 1)), ErrInvalidPage)
	checkClientPage(t, nativeCursor{}, clientWindow(1, 2, "", false, clientFirst, strings.Replace(clientSecond, `"rows":[]`, `"rows":null`, 1)), ErrInvalidPage)
	valid := clientWindow(1, 1, "", false, clientFirst)
	for _, tc := range [][2]string{
		{`"version":1`, `"version":2`}, {clientProcess, "one"}, {"4f89", "5f89"}, {"a82c", "782c"},
		{`"more":false,`, ""}, {`"gap":"",`, ""}, {`"gap":""`, `"gap":null`}, {`"latest":1`, `"latest":1,"latest":1`},
		{"16876", "16877"}, {"43.123456789Z", "43.1234567890Z"}, {"00:01:00Z", "00:01:00+00:00"},
		{"00:01:00Z", "00:01:01Z"}, {`"rows":[` + clientRow + `]`, `"rows":[]`}, {`"download":5`, `"download":4`},
		{`"observed":2,`, ""}, {`"reason":"",`, ""}, {`"upload":3`, `"upload":-1`}, {`"upload":3`, `"upload":9223372036854775808`},
		{`"host":"",`, ""}, {`"rulePayload":""`, `"rulePayload":null`}, {`"origin":1`, `"origin":0`}, {"aaaaaaaa", "AAAAAAAA"},
		{`"ProbeTCP"`, `null`}, {"ProbeTCP", "secret/path"}, {`"Selector"`, `"Relay"`}, {`,"groupTypes":["Selector"]`, ""},
		{`"Direct"`, `""`}, {`"Direct"`, `"/private"`}, {`"host":""`, `"host":"` + strings.Repeat("x", 1017) + `"`},
	} {
		t.Run(tc[0], func(t *testing.T) {
			checkClientPage(t, nativeCursor{}, strings.Replace(valid, tc[0], tc[1], 1), ErrInvalidPage)
		})
	}
	for _, body := range []string{`{`, `null`, emptyWindow + `{}`, strings.Replace(emptyWindow, `[]`, `null`, 1), strings.Replace(emptyWindow, `"latest":0,`, "", 1)} {
		checkClientPage(t, nativeCursor{}, body, ErrInvalidPage)
	}
}

func TestNativeClientRows(t *testing.T) {
	check := func(up, down int64, rows string, want error) {
		t.Helper()
		m := strings.Replace(clientFirst, `"upload":3,"download":5,"rows":[`+clientRow+`]`, fmt.Sprintf(`"upload":%d,"download":%d,"rows":[%s]`, up, down, rows), 1)
		checkClientPage(t, nativeCursor{}, clientWindow(1, 1, "", false, m), want)
	}
	unknown := `{"origin":0,"marker":"","sourceIP":"","host":"","rule":"","rulePayload":"","chain":[],"terminalType":""}`
	check(3, 5, strings.Replace(clientRow, clientLabels, unknown, 1), nil)
	direct := strings.NewReplacer(`,"ProbeTCP"`, "", `,"groupTypes":["Selector"]`, "").Replace(clientRow)
	check(3, 5, direct, nil)
	check(3, 5, strings.Replace(direct, `"Direct"`, `"Direct","groupTypes":null`, 1), ErrInvalidPage)
	check(3, 5, strings.Replace(clientRow, `"upload":3`, `"upload":-1`, 1), ErrInvalidPage)
	check(3, 5, strings.Replace(clientRow, `"download":5`, `"download":4`, 1), ErrInvalidPage)
	check(3, 5, strings.Replace(clientRow, clientLabels, strings.Replace(unknown, `}`, `,"groupTypes":[]}`, 1), 1), ErrInvalidPage)
	check(6, 10, clientRow+","+clientRow, ErrInvalidPage)
	check(6, 10, clientRow+","+strings.Replace(clientRow, `"host":"","rule":"NETWORK"`, `"rule":"NETWORK","host":""`, 1), ErrInvalidPage)
	check(2, 0, clientUnsafe+","+clientUnsafe, ErrInvalidPage)
	check(1, 0, strings.Replace(clientUnsafe, `{}`, `{"x":0}`, 1), ErrInvalidPage)
	check(1, 0, strings.Replace(clientUnsafe, `"observed":0`, `"observed":1`, 1), ErrInvalidPage)
	overflow := strings.Replace(clientUnsafe, `unsafe`, `overflow`, 1)
	huge := strings.Replace(clientUnsafe, `"upload":1`, `"upload":9223372036854775807`, 1)
	check(1, 5, huge+","+strings.Replace(huge, `unsafe`, `overflow`, 1)+","+clientRow, ErrInvalidPage)
	var rows []string
	for i := range 1025 {
		rows = append(rows, strings.Replace(clientRow, `"observed":2`, fmt.Sprintf(`"observed":%d`, i), 1))
	}
	check(3074, 5120, strings.Join(rows[:1024], ",")+","+overflow+","+clientUnsafe, nil)
	check(3075, 5125, strings.Join(rows, ","), ErrInvalidPage)
}

func TestNativeClientTransport(t *testing.T) {
	for status, want := range map[int]error{401: ErrUnauthorized, 403: ErrUnauthorized, 404: ErrIncompatible, 503: ErrOffline, 302: ErrIncompatible, 200: ErrTooLarge} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/traffic/minutes" {
					t.Error("followed redirect")
				}
				w.Header().Set("Location", "/private")
				w.WriteHeader(status)
				if status == 200 {
					io.WriteString(w, strings.Repeat(" ", 4<<20))
				}
				io.WriteString(w, "private response")
			}))
			defer s.Close()
			_, err := controllerClient(t, s.URL, "test").Minutes(t.Context(), nativeCursor{})
			if !errors.Is(err, want) || (status == 200 && !errors.Is(err, ErrInvalidPage)) {
				t.Fatalf("got %v, want %v", err, want)
			}
		})
	}
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") }))
	defer s.Close()
	for _, secret := range []string{"", "  "} {
		if _, err := controllerClient(t, s.URL, secret).Minutes(t.Context(), nativeCursor{}); err != ErrUnauthorized {
			t.Fatalf("empty secret: %v", err)
		}
	}
	if _, err := controllerClient(t, s.URL, "test").Minutes(t.Context(), nativeCursor{Process: "bad&after=2"}); err != ErrInvalidPage {
		t.Fatalf("invalid cursor: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := controllerClient(t, s.URL, "test").Minutes(ctx, nativeCursor{}); err != context.Canceled {
		t.Fatalf("canceled: %v", err)
	}
}
