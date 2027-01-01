package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/jfriend615/arrctl/internal/output"
	"github.com/spf13/cobra"
)

func tautulliCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tautulli",
		Short: "View Plex activity via Tautulli",
		Args:  parentCommandArgs("tautulli"),
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
		Long: `arrctl tautulli - View Plex activity via Tautulli

Commands:
  now        Show who is currently streaming
  stale      Show stale media candidates (rarely watched + old)
  recent-tv  Show one user's recently played TV episodes
  top-tv     Show one user's most played TV series`,
		Example: `  arrctl tautulli now
  arrctl tautulli stale
  arrctl tautulli stale --library Movies --min-days 365 --max-plays 1 --min-size-gb 4
  arrctl tautulli recent-tv --user-id 12345 --days 14 --format json
  arrctl tautulli top-tv --user-id 12345 --days 365 --limit 10`,
	}
	cmd.AddCommand(&cobra.Command{Use: "now", Short: "Show who is currently streaming", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		c, _, err := serviceClient("tautulli")
		if err != nil {
			return err
		}
		var resp struct {
			Response struct {
				Result, Message string
				Data            struct {
					Sessions []map[string]any `json:"sessions"`
				} `json:"data"`
			} `json:"response"`
		}
		if err := c.Tautulli(cmd.Context(), "get_activity", nil, &resp); err != nil {
			return exitErr(2, err)
		}
		if resp.Response.Result != "success" {
			return exitErr(2, fmt.Errorf("tautulli api error: %s", resp.Response.Message))
		}
		if len(resp.Response.Data.Sessions) == 0 {
			if !quiet {
				fmt.Fprintln(cmd.ErrOrStderr(), "No active streams")
			}
			return exitErr(1, nil)
		}
		if quiet {
			return nil
		}
		rows := [][]string{}
		for _, s := range resp.Response.Data.Sessions {
			rows = append(rows, output.ToStrings(
				firstNonEmpty(s["user"], s["friendly_name"], "Unknown"),
				firstNonEmpty(s["full_title"], s["title"], "Unknown"),
				fmt.Sprintf("%s%%", firstNonEmpty(s["progress_percent"], 0)),
				firstNonEmpty(s["video_full_resolution"], s["quality_profile"], "Unknown"),
				firstNonEmpty(s["transcode_decision"], "Unknown"),
				firstNonEmpty(s["state"], "Unknown"),
			))
		}
		return render(resp.Response.Data.Sessions, []string{"User", "Title", "Progress", "Quality", "Transcode", "State"}, rows)
	}})
	stale := &cobra.Command{Use: "stale", Short: "Show stale media candidates", Args: func(cmd *cobra.Command, args []string) error {
		if err := cobra.NoArgs(cmd, args); err != nil {
			return exitErr(2, err)
		}
		return nil
	}, RunE: func(cmd *cobra.Command, args []string) error {
		lib, _ := cmd.Flags().GetString("library")
		minDays, _ := cmd.Flags().GetInt("min-days")
		maxPlays, _ := cmd.Flags().GetInt("max-plays")
		minSize, _ := cmd.Flags().GetFloat64("min-size-gb")
		limit, _ := cmd.Flags().GetInt("limit")
		jsonFlag, _ := cmd.Flags().GetBool("json")
		useJSON := format == "json" || jsonFlag
		if minDays < 0 {
			return exitErr(2, errors.New("--min-days must be a non-negative integer"))
		}
		if maxPlays < 0 {
			return exitErr(2, errors.New("--max-plays must be a non-negative integer"))
		}
		if minSize < 0 || math.IsNaN(minSize) || math.IsInf(minSize, 0) {
			return exitErr(2, errors.New("--min-size-gb must be a non-negative number"))
		}
		if limit <= 0 {
			return exitErr(2, errors.New("--limit must be greater than 0"))
		}
		c, _, err := serviceClient("tautulli")
		if err != nil {
			return exitErr(2, err)
		}
		var lresp struct {
			Response struct {
				Result, Message string
				Data            []map[string]any `json:"data"`
			} `json:"response"`
		}
		if err := c.Tautulli(cmd.Context(), "get_libraries", nil, &lresp); err != nil {
			return exitErr(2, err)
		}
		if lresp.Response.Result != "success" {
			return exitErr(2, errors.New(lresp.Response.Message))
		}
		selected := []map[string]any{}
		for _, li := range lresp.Response.Data {
			if lib == "" || strings.EqualFold(fmt.Sprint(li["section_name"]), lib) || fmt.Sprint(li["section_id"]) == lib {
				selected = append(selected, li)
			}
		}
		if len(selected) == 0 && lib != "" {
			return exitErr(2, fmt.Errorf("library not found: %s", lib))
		}
		items := []map[string]any{}
		for _, li := range selected {
			libraryName := firstNonEmpty(li["section_name"], "Unknown")
			var mresp struct {
				Response struct {
					Result, Message string
					Data            struct {
						Data []map[string]any `json:"data"`
					} `json:"data"`
				} `json:"response"`
			}
			if err := c.Tautulli(cmd.Context(), "get_library_media_info", map[string]string{"section_id": fmt.Sprint(li["section_id"]), "length": "10000"}, &mresp); err != nil {
				return exitErr(2, err)
			}
			if mresp.Response.Result != "success" {
				return exitErr(2, errors.New(mresp.Response.Message))
			}
			for _, it := range mresp.Response.Data.Data {
				if isNilish(it["library_name"]) {
					it["library_name"] = firstNonEmpty(it["section_name"], libraryName)
				}
				items = append(items, it)
			}
		}
		now := time.Now().Unix()
		out := []map[string]any{}
		for _, it := range items {
			size := toInt64(it["file_size"])
			plays := int(toInt64(it["play_count"]))
			last := toInt64(it["last_played"])
			added := toInt64(it["added_at"])
			days := daysSinceLastPlayed(now, last, added)
			if float64(size) < minSize*1073741824 || plays > maxPlays || days < minDays {
				continue
			}
			sizeGB := math.Floor((float64(size)/1073741824)*100) / 100
			staleScore := computeStaleScore(sizeGB, days, plays, maxPlays)
			it["file_size"] = size
			it["play_count"] = plays
			it["last_played"] = last
			it["added_at"] = added
			it["days_since_last_played"] = days
			it["size_gb"] = sizeGB
			it["stale_score"] = staleScore
			out = append(out, it)
		}
		sort.Slice(out, func(i, j int) bool {
			si, sj := toFloat64(out[i]["stale_score"]), toFloat64(out[j]["stale_score"])
			if si != sj {
				return si > sj
			}
			fi, fj := toInt64(out[i]["file_size"]), toInt64(out[j]["file_size"])
			if fi != fj {
				return fi > fj
			}
			return toInt64(out[i]["last_played"]) < toInt64(out[j]["last_played"])
		})
		if len(out) > limit {
			out = out[:limit]
		}
		if len(out) == 0 {
			if !quiet {
				fmt.Fprintln(cmd.ErrOrStderr(), "No stale candidates found")
			}
			return exitErr(1, nil)
		}
		if useJSON {
			return output.PrintJSON(out)
		}
		rows := [][]string{}
		totalSize := int64(0)
		for _, it := range out {
			totalSize += toInt64(it["file_size"])
			lastPlayed := "Never"
			if toInt64(it["last_played"]) > 0 {
				lastPlayed = formatUnixDateUTC(toInt64(it["last_played"]))
			}
			dateAdded := "Unknown"
			if toInt64(it["added_at"]) > 0 {
				dateAdded = formatUnixDateUTC(toInt64(it["added_at"]))
			}
			rows = append(rows, output.ToStrings(
				firstNonEmpty(it["library_name"], it["section_name"], "Unknown"),
				firstNonEmpty(it["media_type"], "unknown"),
				firstNonEmpty(it["title"], it["sort_title"], "Unknown"),
				it["size_gb"],
				it["play_count"],
				lastPlayed,
				dateAdded,
			))
		}
		if err := render(out, []string{"Library", "Type", "Title", "Size(GB)", "Plays", "Last Played", "Date Added"}, rows); err != nil {
			return err
		}
		if output.IsTable(output.Mode(format)) && !quiet {
			fmt.Fprintf(cmd.ErrOrStderr(), "%d stale candidate(s) | total size: %.2f GiB\n", len(out), float64(totalSize)/1073741824)
		}
		return nil
	}}
	stale.Flags().String("library", "", "Filter by library name or section ID")
	stale.Flags().Int("min-days", 180, "Minimum days since last played")
	stale.Flags().Int("max-plays", 2, "Maximum play count to include")
	stale.Flags().Float64("min-size-gb", 1, "Minimum file size in GiB")
	stale.Flags().Int("limit", 50, "Maximum number of results")
	stale.Flags().Bool("json", false, "Shortcut for --format=json")
	stale.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return exitErr(2, err)
	})
	cmd.AddCommand(stale, tautulliRecentTVCmd(), tautulliTopTVCmd())
	return cmd
}

func formatUnixDateUTC(timestamp int64) string {
	return time.Unix(timestamp, 0).UTC().Format("2006-01-02")
}

func firstNonEmpty(vals ...any) string {
	for _, v := range vals {
		if s := normalizeString(v); s != "" {
			return s
		}
	}
	return ""
}

func isNilish(v any) bool {
	return normalizeString(v) == ""
}

func normalizeString(v any) string {
	if v == nil {
		return ""
	}
	s := strings.TrimSpace(fmt.Sprint(v))
	if s == "" || s == "<nil>" {
		return ""
	}
	return s
}

func computeStaleScore(sizeGB float64, daysSinceLastPlayed, plays, maxPlays int) float64 {
	sizeScore := materializeFloat64(sizeGB * 0.6)
	ageScore := materializeFloat64((float64(daysSinceLastPlayed) / 365.0) * 0.3)
	playScore := materializeFloat64(float64((maxPlays+1)-plays) * 0.1)
	return materializeFloat64(materializeFloat64(sizeScore+ageScore) + playScore)
}

//go:noinline
func materializeFloat64(v float64) float64 {
	// Bash computes this formula through jq. Materializing each term prevents
	// fused operations from changing the final JSON value by one ULP.
	return v
}

func daysSinceLastPlayed(nowEpoch, lastPlayed, addedAt int64) int {
	if lastPlayed > 0 {
		return int(math.Max(0, float64((nowEpoch-lastPlayed)/86400)))
	}
	return 999999
}

func toFloat64(v any) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case float32:
		return float64(t)
	case int64:
		return float64(t)
	case int:
		return float64(t)
	case string:
		f := 0.0
		fmt.Sscanf(t, "%f", &f)
		return f
	case json.Number:
		f, _ := t.Float64()
		return f
	default:
		return float64(toInt64(v))
	}
}
