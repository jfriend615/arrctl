package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// Fixture rows follow the response examples in the Tautulli API reference.
const (
	historyFixture = `{"response":{"result":"success","message":null,"data":{"draw":1,"recordsTotal":1000,"recordsFiltered":250,"data":[
		{"date":1462687607,"friendly_name":"Mother of Dragons","full_title":"Game of Thrones - The Red Woman","grandparent_rating_key":351,
		 "grandparent_title":"Game of Thrones","ip_address":"203.0.113.9","location":"wan","machine_id":"lmd93nkn12k29j2lnm","media_index":1,
		 "media_type":"episode","parent_media_index":6,"percent_complete":84,"player":"Castle-PC","rating_key":4348,"session_key":"secret-session",
		 "started":1462680000,"title":"The Red Woman","user":"DanyKhaleesi69","user_id":8008135,"watched_status":1},
		{"date":1462600000,"grandparent_rating_key":"","grandparent_title":"Daily Show","media_index":"","media_type":"episode",
		 "parent_media_index":"","percent_complete":30,"rating_key":4400,"title":"Monday","user_id":8008135,"watched_status":0.25}]}}}`
	topTVFixture = `{"response":{"result":"success","message":null,"data":{"stat_id":"top_tv","stat_type":"total_plays","stat_title":"Most Watched TV Shows","rows":[
		{"content_rating":"TV-MA","friendly_name":"Mother of Dragons","grandparent_rating_key":1219,"guid":"plex://x","last_play":1462380698,"media_type":"episode",
		 "platform":"Castle-PC","rating_key":1219,"row_id":1116,"title":"Game of Thrones","total_duration":213302,"total_plays":69,"user":"DanyKhaleesi69","users_watched":""}]}}}`
)

// runTautulliFixture runs the CLI against a fixture server and returns stdout,
// stderr, the queries received by command, and the command error.
func runTautulliFixture(t *testing.T, version string, responses map[string]string, args ...string) (string, string, map[string]url.Values, error) {
	t.Helper()
	oldCfgPath, oldFormat, oldQuiet, oldStdout := cfgPath, format, quiet, os.Stdout
	t.Cleanup(func() { cfgPath, format, quiet, os.Stdout = oldCfgPath, oldFormat, oldQuiet, oldStdout })
	t.Setenv("TAUTULLI_URL", "")
	t.Setenv("TAUTULLI_API_KEY", "")

	queries := map[string]url.Values{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		command := q.Get("cmd")
		queries[command] = q
		if r.Method != http.MethodGet {
			t.Errorf("expected GET, got %s", r.Method)
		}
		if command == "get_tautulli_info" {
			_, _ = io.WriteString(w, `{"response":{"result":"success","data":{"tautulli_version":"`+version+`"}}}`)
			return
		}
		body, ok := responses[command]
		if !ok {
			t.Errorf("unexpected command: %s", command)
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(ts.Close)

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	var stderr bytes.Buffer
	cmd := rootCmd()
	cmd.SetErr(&stderr)
	cmd.SetArgs(append([]string{"--config", writeArrTestConfig(t, "tautulli", ts.URL), "tautulli"}, args...))
	runErr := cmd.Execute()
	os.Stdout = oldStdout
	_ = w.Close()
	stdout, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(stdout), stderr.String(), queries, runErr
}

func assertExitCode(t *testing.T, err error, want int) {
	t.Helper()
	var ee *exitError
	if !errors.As(err, &ee) || ee.code != want {
		t.Fatalf("expected exit code %d, got %#v", want, err)
	}
}

func assertQuery(t *testing.T, got url.Values, want map[string]string) {
	t.Helper()
	for k, v := range want {
		if got.Get(k) != v {
			t.Errorf("query %s: expected %q, got %q", k, v, got.Get(k))
		}
	}
}

func assertJSON(t *testing.T, got, want string) {
	t.Helper()
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(got)); err != nil {
		t.Fatalf("invalid JSON %q: %v", got, err)
	}
	if compact.String() != want {
		t.Fatalf("unexpected JSON\n got: %s\nwant: %s", compact.String(), want)
	}
}

func TestTautulliRecentTVQueriesOneUserAndOmitsPrivateFields(t *testing.T) {
	stdout, _, queries, err := runTautulliFixture(t, "v2.12.0", map[string]string{"get_history": historyFixture},
		"recent-tv", "--user-id", "8008135", "--days", "7", "--limit", "5", "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	assertQuery(t, queries["get_history"], map[string]string{
		"user_id": "8008135", "media_type": "episode", "length": "5", "grouping": "1",
		"include_activity": "0", "order_column": "date", "order_dir": "desc",
	})
	if _, err := time.Parse("2006-01-02", queries["get_history"].Get("after")); err != nil {
		t.Fatalf("expected YYYY-MM-DD after date: %v", err)
	}
	// An exact match also proves that no user, device or session field is printed.
	assertJSON(t, stdout, `[{"series":"Game of Thrones","season":6,"episode":1,"title":"The Red Woman","last_played_at":"2016-05-08T06:06:47Z","percent_complete":84,"watched":true,"rating_key":4348,"series_rating_key":351},`+
		`{"series":"Daily Show","season":0,"episode":0,"title":"Monday","last_played_at":"2016-05-07T05:46:40Z","percent_complete":30,"watched":false,"rating_key":4400}]`)
}

func TestTautulliTopTVQueriesOneUserAndOmitsPrivateFields(t *testing.T) {
	stdout, _, queries, err := runTautulliFixture(t, "v2.19.2", map[string]string{"get_home_stats": topTVFixture},
		"top-tv", "--user-id", "8008135", "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	assertQuery(t, queries["get_home_stats"], map[string]string{
		"user_id": "8008135", "stat_id": "top_tv", "stats_type": "plays", "time_range": "365", "stats_count": "10", "grouping": "1",
	})
	assertJSON(t, stdout, `[{"series":"Game of Thrones","plays":69,"duration_seconds":213302,"last_played_at":"2016-05-04T16:51:38Z","series_rating_key":1219}]`)
}

func TestTautulliTVHistoryTables(t *testing.T) {
	responses := map[string]string{"get_history": historyFixture, "get_home_stats": topTVFixture}
	for command, want := range map[string][]string{
		"recent-tv": {"Last Played", "S06E01", "The Red Woman", "84%"},
		"top-tv":    {"Plays", "Game of Thrones", "69", "59.3"},
	} {
		stdout, _, _, err := runTautulliFixture(t, "v2.19.2", responses, command, "--user-id", "8008135", "--format", "table")
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range want {
			if !strings.Contains(stdout, s) {
				t.Errorf("%s: expected %q in table:\n%s", command, s, stdout)
			}
		}
		if strings.Contains(stdout, "Dany") || strings.Contains(stdout, "Castle-PC") {
			t.Errorf("%s: table leaked private fields:\n%s", command, stdout)
		}
	}
}

func TestTautulliTVHistoryRejectsInvalidInputBeforeAnyRequest(t *testing.T) {
	for _, command := range []string{"recent-tv", "top-tv"} {
		for _, tt := range []struct {
			args []string
			want string
		}{
			{nil, "--user-id"},
			{[]string{"--user-id", "0"}, "--user-id"},
			{[]string{"--user-id", "1,2"}, "--user-id"},
			{[]string{"--user-id", "0x10"}, "--user-id"},
			{[]string{"--user-id", "-1"}, "--user-id"},
			{[]string{"--user-id", "1", "--limit", "0"}, "--limit"},
			{[]string{"--user-id", "1", "--limit", "101"}, "--limit"},
			{[]string{"--user-id", "1", "--days", "0"}, "--days"},
			{[]string{"--user-id", "1", "--days", "3651"}, "--days"},
			{[]string{"--user-id", "1", "extra"}, "extra"},
		} {
			_, _, queries, err := runTautulliFixture(t, "v2.19.2", nil, append([]string{command}, tt.args...)...)
			assertExitCode(t, err, 2)
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("%s %v: expected %q error, got %v", command, tt.args, tt.want, err)
			}
			if len(queries) != 0 {
				t.Errorf("%s %v: expected no requests, got %v", command, tt.args, queries)
			}
		}
	}
}

func TestTautulliTVHistoryReadsLeadingZeroUserIDAsDecimal(t *testing.T) {
	responses := map[string]string{"get_history": historyFixture, "get_home_stats": topTVFixture}
	for command, api := range map[string]string{"recent-tv": "get_history", "top-tv": "get_home_stats"} {
		_, _, queries, err := runTautulliFixture(t, "v2.19.2", responses, command, "--user-id", "0008008135", "--format", "json")
		if err != nil {
			t.Fatal(err)
		}
		assertQuery(t, queries[api], map[string]string{"user_id": "8008135"})
	}
	// 012345 is valid octal, which an integer flag would turn into 5349.
	_, _, queries, _ := runTautulliFixture(t, "v2.19.2", responses, "top-tv", "--user-id", "012345", "--format", "json")
	assertQuery(t, queries["get_home_stats"], map[string]string{"user_id": "12345"})
}

func TestTautulliTVHistoryRefusesServersThatIgnoreUserID(t *testing.T) {
	for _, version := range []string{"v2.11.1", "v1.4.25", "", "nightly"} {
		for _, command := range []string{"recent-tv", "top-tv"} {
			stdout, _, queries, err := runTautulliFixture(t, version, nil, command, "--user-id", "8008135")
			assertExitCode(t, err, 2)
			if stdout != "" || len(queries) != 1 {
				t.Errorf("version %q: expected only a version request and no output, got %v and %q", version, queries, stdout)
			}
		}
	}
}

func TestTautulliRecentTVRejectsAnotherUsersRows(t *testing.T) {
	stdout, _, _, err := runTautulliFixture(t, "v2.19.2", map[string]string{"get_history": historyFixture},
		"recent-tv", "--user-id", "42", "--format", "json")
	assertExitCode(t, err, 2)
	if stdout != "" {
		t.Fatalf("expected no output, got %q", stdout)
	}
}

func TestTautulliTVHistoryEmptyAndErrorResponses(t *testing.T) {
	apiError := `{"response":{"result":"error","message":"boom","data":null}}`
	for _, tt := range []struct {
		command, api, body string
		code               int
	}{
		{"recent-tv", "get_history", `{"response":{"result":"success","data":{"data":[]}}}`, 1},
		{"top-tv", "get_home_stats", `{"response":{"result":"success","data":{"stat_id":"top_tv","rows":[]}}}`, 1},
		{"recent-tv", "get_history", apiError, 2},
		{"top-tv", "get_home_stats", apiError, 2},
		{"top-tv", "get_home_stats", `{"response":{"result":"success","data":[]}}`, 2},
		{"recent-tv", "get_history", `{"response":{"result":"success","data":null}}`, 2},
		{"recent-tv", "get_history", `{"response":{"result":"success","data":{}}}`, 2},
		{"recent-tv", "get_history", `{"response":{"result":"success","data":{"data":null}}}`, 2},
		{"recent-tv", "get_history", `{"response":{"result":"success","data":{"data":[{"user_id":1,"date":null}]}}}`, 2},
		{"top-tv", "get_home_stats", `{"response":{"result":"success","data":{"stat_id":"top_tv"}}}`, 2},
		{"top-tv", "get_home_stats", `{"response":{"result":"success","data":{"stat_id":"top_tv","rows":[{"title":"A","total_plays":3}]}}}`, 2},
		{"top-tv", "get_home_stats", `{"response":{"result":"success","data":{"stat_id":"top_tv","rows":[{"title":"A","last_play":1462380698}]}}}`, 2},
	} {
		stdout, stderr, _, err := runTautulliFixture(t, "v2.19.2", map[string]string{tt.api: tt.body}, tt.command, "--user-id", "1", "--format", "json")
		assertExitCode(t, err, tt.code)
		if stdout != "" {
			t.Errorf("%s: expected empty stdout, got %q", tt.command, stdout)
		}
		if tt.code == 1 && !strings.Contains(stderr, "No TV history found") {
			t.Errorf("%s: expected empty-history message, got %q", tt.command, stderr)
		}
	}
}
