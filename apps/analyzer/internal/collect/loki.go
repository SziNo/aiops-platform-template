package collect

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/model"
)

// errorFilter keeps the lines that look like errors, in JSON, logfmt or plain text: Loki filters, so only those
// lines travel. The analysis counts error lines and shows a few; the rest of the logs would only cost.
const errorFilter = `(?i)(error|fatal|panic|exception|traceback|critical)`

type lokiAnswer struct {
	Status string `json:"status"`
	Data   struct {
		Result []struct {
			Stream map[string]string `json:"stream"`
			Values [][2]string       `json:"values"` // [unix nanoseconds, line]
		} `json:"result"`
	} `json:"data"`
}

// logs reads the error-looking lines of the window's namespaces (Alloy labels every line with namespace, pod,
// container and app) and reads each line's fields: JSON, logfmt, or plain text. The parsing happens here, when the
// lines are read, not in Alloy: it needs no change in the observability stack, and works on lines already stored.
func (c *Collector) logs(ctx context.Context, w Window) ([]model.LogLine, error) {
	if len(w.Namespaces) == 0 {
		return nil, nil // without a namespace the query would read every log of the cluster
	}
	q := url.Values{}
	q.Set("query", fmt.Sprintf(`{namespace=~"%s"} |~ %q`, regexAlternation(w.Namespaces), errorFilter))
	q.Set("start", strconv.FormatInt(w.From.UnixNano(), 10))
	q.Set("end", strconv.FormatInt(w.To.UnixNano(), 10))
	q.Set("limit", strconv.Itoa(c.Limits.Logs))
	// The NEWEST lines when there are more than the limit (they are sorted back into time order below). Forward
	// kept the oldest ones: in the live test (P7) an earlier incident's 1000 lines filled the limit, and the new
	// cause's errors were not in the snapshot at all.
	q.Set("direction", "backward")
	var a lokiAnswer
	if err := getJSON(ctx, c.HTTP, c.Sources.Loki+"/loki/api/v1/query_range?"+q.Encode(), nil, &a); err != nil {
		return nil, err
	}
	var out []model.LogLine
	for _, r := range a.Data.Result {
		service := r.Stream["app"]
		if service == "" {
			service = r.Stream["container"]
		}
		for _, v := range r.Values {
			ns, err := strconv.ParseInt(v[0], 10, 64)
			if err != nil {
				continue
			}
			l := ParseLine(v[1])
			l.Time = time.Unix(0, ns).UTC()
			l.Service = service
			l.Container = r.Stream["container"]
			out = append(out, l)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time.Before(out[j].Time) })
	return out, nil
}

var (
	logfmtPair   = regexp.MustCompile(`(\w[\w.]*)=("(?:[^"\\]|\\.)*"|\S+)`)
	plainLevel   = regexp.MustCompile(`(?i)\b(fatal|panic|critical|error|err|warn|warning|info|debug)\b`)
	levelAliases = map[string]string{"err": "error", "warning": "warn", "crit": "critical", "eror": "error"}
)

// ParseLine reads one log line's level, message, trace id and fields: a JSON object, logfmt (key=value pairs), or
// plain text (the first level word in it, the whole line as the message).
func ParseLine(line string) model.LogLine {
	l := model.LogLine{Message: line, Fields: map[string]any{}}
	trimmed := strings.TrimSpace(line)
	switch {
	case strings.HasPrefix(trimmed, "{"):
		if err := json.Unmarshal([]byte(trimmed), &l.Fields); err == nil {
			l.Level = field(l.Fields, "level", "lvl", "severity", "log.level")
			if m := field(l.Fields, "msg", "message", "event"); m != "" {
				l.Message = m
			}
			l.TraceID = field(l.Fields, "trace_id", "traceId", "traceID", "trace.id")
		}
	case logfmtPair.MatchString(trimmed) && strings.Contains(trimmed, "level="):
		for _, m := range logfmtPair.FindAllStringSubmatch(trimmed, -1) {
			l.Fields[m[1]] = strings.Trim(m[2], `"`)
		}
		l.Level = field(l.Fields, "level", "lvl")
		if m := field(l.Fields, "msg", "message"); m != "" {
			l.Message = m
		}
		l.TraceID = field(l.Fields, "trace_id", "traceID")
	default:
		if m := plainLevel.FindString(trimmed); m != "" {
			l.Level = m
		}
	}
	l.Level = strings.ToLower(l.Level)
	if alias, ok := levelAliases[l.Level]; ok {
		l.Level = alias
	}
	return l
}

func field(fields map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := fields[k]; ok {
			if s, ok := v.(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}
