package config

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const testLineup = `
default: main
lineups:
  main:  {extraction: service, judgement: cmd}
  spare: {extraction: cmd, judgement: cmd}
profiles:
  cmd:         {maker: a, model: model-a, runs: maker, call: claude-command}
  service:     {maker: b, model: model-b, runs: own, call: openai-compatible, connection: my-server}
  native:      {model: model-c, call: anthropic-service, connection: limited}
  no-limit:    {model: model-c, call: anthropic-service, connection: keyed}
  other-call:  {model: model-d, call: carrier-pigeon}
  no-server:   {model: model-e, call: openai-service, connection: elsewhere}
  keyless-o:   {model: model-h, call: openai-service, connection: my-server}
  keyless-a:   {model: model-h, call: anthropic-service, connection: my-server}
  builtin:     {model: model-h, call: openai-compatible, connection: openai}
  hidden:      {model: model-h, call: openai-compatible, connection: hidden-body}
  unconnected: {model: model-f, call: openai-service}
  connected:   {model: model-g, call: agy-command, connection: my-server}
  no-model:    {call: agy-command}
makers: {a: {country: xx}}
`

func resolve(path, tier, profile string) (*Target, error) {
	l, err := LoadLineup(path)
	if err != nil {
		return nil, err
	}
	if profile != "" {
		return l.Target(profile)
	}
	return l.Serve("", Served{Tier: tier})
}

func lineupFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "lineup.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestResolveTarget_Refusals(t *testing.T) {
	useConfig(t, `providers:
  my-server: {base_url: 'http://localhost:1'}
  keyed: {base_url: 'http://localhost:1', api_key_env: CHEAPSHOT_TEST_KEY}
  hidden-body: {base_url: 'http://localhost:1', extra_body: {seed: 1}}`)
	t.Setenv("CHEAPSHOT_TEST_KEY", "k")
	t.Setenv("OPENAI_API_KEY", "")
	path := lineupFile(t, testLineup)
	for name, tt := range map[string]struct {
		tier, profile string
		want          []string
	}{
		"unknown tier":                {"judging", "", []string{`unknown tier "judging"`, "extraction, judgement"}},
		"unknown profile":             {"", "judgement", []string{`unknown profile "judgement"`, "cmd"}},
		"unknown call":                {"", "other-call", []string{`"other-call"`, `unknown call "carrier-pigeon"`}},
		"connection not configured":   {"", "no-server", []string{`"no-server"`, "connection", `"elsewhere"`, "my-server"}},
		"service without connection":  {"", "unconnected", []string{`"unconnected"`, "needs a connection"}},
		"command with a connection":   {"", "connected", []string{`"connected"`, "takes no connection", "under agy-command in the providers"}},
		"anthropic without a limit":   {"", "no-limit", []string{`"keyed"`, "max_tokens"}},
		"openai service, no key":      {"", "keyless-o", []string{`"my-server"`, "no API key", "openai-service"}},
		"anthropic service, no key":   {"", "keyless-a", []string{`"my-server"`, "no API key", "anthropic-service"}},
		"built-in, no key":            {"", "builtin", []string{`"openai"`, "OPENAI_API_KEY"}},
		"settings on the connection":  {"", "hidden", []string{`connection "hidden-body" sets extra_body`, "settings of the profile"}},
		"profile that names no model": {"", "no-model", []string{`"no-model"`, "no model"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := resolve(path, tt.tier, tt.profile)
			wantError(t, err, tt.want...)
		})
	}

	_, err := resolve(filepath.Join(t.TempDir(), "none.yaml"), "", "a")
	wantError(t, err, "none.yaml")
}

func TestResolveTarget_TakesModelFromTheLineupAndTheRestFromTheConnection(t *testing.T) {
	useConfig(t, `providers:
  my-server: {base_url: 'http://localhost:1', model: ignored, api_key_env: CHEAPSHOT_TEST_KEY, concurrency: 3, timeout: 7m}
  limited: {base_url: 'http://localhost:2', api_key_env: CHEAPSHOT_TEST_KEY, max_tokens: 50}`)
	t.Setenv("CHEAPSHOT_TEST_KEY", "k")
	path := lineupFile(t, testLineup)

	target, err := resolve(path, "", "service")
	if err != nil {
		t.Fatal(err)
	}
	if target.Name != "service" || target.Model != "model-b" || target.APIKey != "k" || target.BaseURL != "http://localhost:1" ||
		target.Concurrency != 3 || target.Timeout != 7*time.Minute || target.Format != "openai" {
		t.Errorf("got %+v", target)
	}
	if target, err = resolve(path, "", "native"); err != nil || target.Format != "anthropic" || target.MaxTokens != 50.0 {
		t.Errorf("got %+v, %v", target, err)
	}
	if target, err = resolve(path, "judgement", ""); err != nil || target.Call != CallClaude || target.Model != "model-a" {
		t.Errorf("got %+v, %v", target, err)
	}
}

func TestLoadLineup_Refusals(t *testing.T) {
	const good = `
default: one
lineups: {one: {extraction: a, judgement: b}, two: {extraction: b, judgement: b}}
profiles: {a: {model: m, call: agy-command}, b: {model: n, call: agy-command}}
`
	if _, err := resolve(lineupFile(t, good), "", "a"); err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		old, changed string
		want         []string
	}{
		"an unknown key":                {"default: one", "default: one\ntiers: {extraction: a}", []string{"tiers"}},
		"an unknown key of a profile":   {"{model: m,", "{model: m, concurrency: 3,", []string{"concurrency"}},
		"a line-up without a tier":      {"{extraction: b, judgement: b}", "{extraction: b}", []string{`line-up "two"`, "extraction and to judgement"}},
		"a prompt's unknown profile":    {"{extraction: b,", "{sorting: c, extraction: b,", []string{`line-up "two", sorting`, `unknown profile "c"`}},
		"a profile that is not defined": {"{extraction: a,", "{extraction: c,", []string{`line-up "one", extraction`, `unknown profile "c"`, "a, b"}},
		"no default":                    {"default: one", "", []string{"default must name a line-up", "one, two"}},
		"a default that is no line-up":  {"default: one", "default: three", []string{`not "three"`, "one, two"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := resolve(lineupFile(t, strings.Replace(good, tt.old, tt.changed, 1)), "", "a")
			wantError(t, err, tt.want...)
		})
	}
}

func TestServe_APromptGoesBeforeItsTier(t *testing.T) {
	useConfig(t, "providers: {my-server: {base_url: 'http://localhost:1'}}")
	l, err := LoadLineup(lineupFile(t, strings.Replace(testLineup, "spare: {extraction: cmd,", "spare: {weigh: service, extraction: cmd,", 1)))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ use, prompt, profile, lineup string }{
		{"spare", "weigh", "service", "spare"},
		{"spare", "sort", "cmd", "spare"},
		{"", "weigh", "cmd", "main"},
	} {
		if target, err := l.Serve(tt.use, Served{Prompt: tt.prompt, Tier: "judgement"}); err != nil || target.Name != tt.profile || target.Lineup != tt.lineup {
			t.Errorf("%v: got %+v, %v", tt, target, err)
		}
	}
	_, err = l.Serve("other", Served{Prompt: "weigh", Tier: "judgement"})
	wantError(t, err, `no line-up "other"`, "main, spare")
	if named := l.Prompts(); !slices.Equal(named, []string{"weigh"}) {
		t.Errorf("got the prompts %v", named)
	}
	if order := l.Columns(); !slices.Equal(order[:4], []string{"service", "cmd", "builtin", "connected"}) || len(order) != len(l.Profiles) {
		t.Errorf("got the columns %v", order)
	}
}

func TestServe_AFormGoesBeforeItsPrompt(t *testing.T) {
	useConfig(t, "")
	l, err := LoadLineup(lineupFrom(t, takenOver, `
from: base/lineup.yaml
lineups:
  main:  {sort.late: cmd, weigh.new: big}
  spare: {weigh: cmd, weigh.new: big, weigh.old: cmd}
`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		use, prompt, form, profile string
		isBarred                   bool
	}{
		{"main", "sort", "late", "cmd", false},
		{"main", "sort", "early", "big", true}, // by its prompt, which the other file names
		{"main", "weigh", "new", "big", true},
		{"main", "weigh", "old", "cmd", false}, // by its tier
		{"spare", "weigh", "new", "big", true},
		{"spare", "weigh", "other", "cmd", false},
	} {
		target, err := l.Serve(tt.use, Served{tt.prompt, tt.form, "extraction"})
		if err != nil || target.Name != tt.profile {
			t.Errorf("%v: got %+v, %v", tt, target, err)
		} else if err := target.CheckRestricted(); (err != nil) != tt.isBarred {
			t.Errorf("%v: the rule is held against the form's own profile, got %v", tt, err)
		}
	}

	choices, err := l.Choices(Served{"weigh", "new", "extraction"}, true)
	if err != nil || choices[0].Profile != "big" || !choices[0].IsLeftOut || !slices.Equal(choices[0].Lineups, []string{"main", "spare"}) {
		t.Errorf("got %+v, %v", choices, err)
	}
	if !slices.Equal(l.Named, []string{"sort.late", "weigh", "weigh.new", "weigh.old"}) {
		t.Errorf("got %v", l.Named)
	}
}

func TestChoices(t *testing.T) {
	const rule = "raw_articles: {refuse: [{maker_country: xx, runs: [maker]}]}\n"
	l, err := LoadLineup(lineupFile(t, `
default: main
lineups:
  main:    {extraction: service, judgement: cmd}
  a-first: {extraction: tuned, judgement: cmd, sort: service}
  spare:   {extraction: cmd, judgement: cmd}
  twin:    {extraction: service, judgement: tuned}
profiles:
  cmd:     {maker: a, model: model-a, runs: maker, call: claude-command}
  another: {maker: a, model: model-z, runs: own, call: claude-command}
  tuned:   {maker: b, model: model-b, call: openai-compatible, connection: my-server, settings: {top_k: 3, chat: {think: false}}}
  service: {maker: b, model: model-b, call: openai-compatible, connection: my-server}
makers: {a: {country: xx}}
`+rule))
	if err != nil {
		t.Fatal(err)
	}
	service, tuned := Choice{Profile: "service", Model: "model-b", Maker: "b"}, Choice{Profile: "tuned", Model: "model-b", Maker: "b", Settings: `{"chat":{"think":false},"top_k":3}`}
	cmd, another := Choice{Profile: "cmd", Model: "model-a", Maker: "a"}, Choice{Profile: "another", Model: "model-z", Maker: "a"}
	in := func(c Choice, lineups ...string) Choice { c.Lineups = lineups; return c }
	barred := func(c Choice) Choice { c.IsLeftOut = true; return c }
	for _, tt := range []struct {
		prompt       string
		isRestricted bool
		want         []Choice
	}{
		{"weigh", false, []Choice{in(service, "main", "twin"), in(tuned, "a-first"), in(cmd, "spare"), another}},
		{"sort", false, []Choice{in(service, "main", "a-first", "twin"), in(cmd, "spare"), another, tuned}},
		// The rule cannot be applied to service, whose maker has no country: it is left for CheckRestricted.
		{"sort", true, []Choice{in(service, "main", "a-first", "twin"), barred(in(cmd, "spare")), another, tuned}},
	} {
		if choices, err := l.Choices(Served{Prompt: tt.prompt, Tier: "extraction"}, tt.isRestricted); err != nil || !reflect.DeepEqual(choices, tt.want) {
			t.Errorf("%s, restricted %v: got\n%+v, %v, want\n%+v", tt.prompt, tt.isRestricted, choices, err, tt.want)
		}
	}
}

func TestSettings_OfAServer(t *testing.T) {
	useConfig(t, "providers: {my-server: {base_url: 'http://localhost:1'}}")
	of := func(call, settings string) string {
		return lineupFile(t, "default: l\nlineups: {l: {extraction: p, judgement: p}}\nprofiles: {p: {model: m, "+call+", settings: "+settings+"}}")
	}
	const server = "call: openai-compatible, connection: my-server"
	target, err := resolve(of(server, "{b: {y: 1, x: <a>}, a: 2.0}"), "judgement", "")
	if err != nil || target.SettingsText() != `{"a":2,"b":{"x":"\u003ca\u003e","y":1}}` {
		t.Errorf("got %+v, %v", target, err)
	}
	if target, err = resolve(of(server, "{}"), "judgement", ""); err != nil || target.SettingsText() != "" {
		t.Errorf("empty settings are none: got %+v, %v", target, err)
	}
	for want, tt := range map[string][2]string{
		"max_tokens is no":                          {server, "{max_tokens: 5}"},
		"response_format is no":                     {server, "{response_format: {type: text}}"},
		"p\": settings: output_config.format is no": {server, "{output_config: {effort: low, format: {type: text}}}"},
		"output_config must hold fields":            {server, "{output_config: low}"},
		"unsupported":                               {server, "{chat: {1: a}}"},
		"cannot unmarshal !!str `":                  {server, "none"},
	} {
		_, err := LoadLineup(of(tt[0], tt[1]))
		wantError(t, err, want)
	}
}

func TestSettings_OfACommandAreFlags(t *testing.T) {
	useConfig(t, "")
	of := func(call, settings string) string {
		return lineupFile(t, "default: l\nlineups: {l: {extraction: p, judgement: p}}\nprofiles: {p: {maker: a, model: m, call: "+call+", settings: "+settings+"}}")
	}
	for _, call := range []string{CallClaude, CallAgy} {
		target, err := resolve(of(call, "{max-turns: 3, effort: high, debug: true, share: 0.5}"), "judgement", "")
		if err != nil {
			t.Fatal(err)
		}
		if flags := target.Flags(); !slices.Equal(flags, []string{"--debug", "--effort", "high", "--max-turns", "3", "--share", "0.5"}) ||
			target.SettingsText() != `{"debug":true,"effort":"high","max-turns":3,"share":0.5}` || target.Maker != "a" {
			t.Errorf("%s: got %q of %+v", call, flags, target)
		}
		if target, err = resolve(of(call, "{}"), "judgement", ""); err != nil || target.Flags() != nil || target.SettingsText() != "" {
			t.Errorf("%s: empty settings are none: got %+v, %v", call, target, err)
		}
		for settings, want := range map[string]string{
			"{effort: high, model: other}": "model is no setting of " + call,
			"{output-format: text}":        "output-format is no setting of " + call,
			"{model=other: true}":          `"model=other" is no name of a flag`,
			"{--effort: high}":             `"--effort" is no name of a flag`,
			"{effort: --model}":            "effort must be a text or a number",
			"{effort: ''}":                 "effort must be",
			"{effort: false}":              "effort must be",
			"{effort: {level: high}}":      "effort must be",
			"{effort: }":                   "effort must be",
		} {
			_, err := LoadLineup(of(call, settings))
			wantError(t, err, `profile "p": settings: `+want)
		}
	}
}

func TestResolveTarget_ACommandHasItsBoundsFromTheConfiguration(t *testing.T) {
	path := lineupFile(t, "default: l\nlineups: {l: {extraction: a, judgement: c}}\nprofiles: {a: {model: m, call: agy-command}, c: {model: n, call: claude-command}}")
	for config, want := range map[string][2]Target{
		"late_trace_mb: 2.5\nproviders: {agy-command: {concurrency: 4, timeout: 15m}, claude-command: {timeout: 7m}}": {
			{ResolvedConfig: ResolvedConfig{Concurrency: 4, Timeout: 15 * time.Minute, LateTrace: 2_500_000}}, {ResolvedConfig: ResolvedConfig{Concurrency: 10, Timeout: 7 * time.Minute, LateTrace: 2_500_000}},
		},
		"providers: {local: {base_url: 'http://localhost:1', timeout: 7m}}": {
			{ResolvedConfig: ResolvedConfig{Concurrency: 10, Timeout: 5 * time.Minute, LateTrace: 16_000_000}}, {ResolvedConfig: ResolvedConfig{Concurrency: 10, Timeout: 5 * time.Minute, LateTrace: 16_000_000}},
		},
	} {
		useConfig(t, config)
		for i, tier := range []string{"extraction", "judgement"} {
			if target, err := resolve(path, tier, ""); err != nil || target.Concurrency != want[i].Concurrency || target.Timeout != want[i].Timeout || target.LateTrace != want[i].LateTrace {
				t.Errorf("%s, %s: got %+v, %v", config, tier, target, err)
			}
		}
	}
	for _, field := range []string{"base_url: 'http://localhost:1'", "model: m", "mode: direct", "format: openai", "api_key_env: K", "max_tokens: 5", "extra_body: {seed: 1}"} {
		useConfig(t, "providers: {agy-command: {timeout: 15m, "+field+"}}")
		_, err := resolve(path, "extraction", "")
		wantError(t, err, `provider "agy-command"`, "takes concurrency and timeout alone")
	}
	for _, value := range []string{"-1", ".nan", ".inf", "1001"} {
		useConfig(t, "late_trace_mb: "+value)
		_, err := resolve(path, "extraction", "")
		wantError(t, err, "late_trace_mb", "is not a number from 0 to 1000")
	}
}

func TestCheckRestricted(t *testing.T) {
	const rule = "raw_articles: {refuse: [{maker_country: xx, runs: [maker, hosted]}, {maker_country: yy, runs: [own]}]}"
	for name, tt := range map[string]struct {
		profile, rule string
		want          []string // nothing: let through
	}{
		"matched":                   {"maker: a, runs: hosted", rule, []string{`"p"`, "raw_articles", "maker_country: xx", "[maker, hosted]"}},
		"matched by a later rule":   {"maker: b, runs: own", rule, []string{"maker_country: yy"}},
		"in capitals":               {"maker: a, runs: maker", strings.ReplaceAll(rule, "xx", "XX"), []string{"maker_country: XX"}},
		"another place":             {"maker: a, runs: own", rule, nil},
		"another country":           {"maker: b, runs: maker", rule, nil},
		"no rule":                   {"maker: b, runs: maker", "", []string{"no rule", "raw_articles"}},
		"an empty rule":             {"maker: b, runs: maker", "raw_articles: {refuse: []}", []string{"no rule"}},
		"no maker":                  {"runs: maker", rule, []string{`"p"`, "maker"}},
		"a maker without a country": {"maker: c, runs: maker", rule, []string{`"p"`, "country"}},
		"no place":                  {"maker: b", rule, []string{`"p"`, "runs"}},
		"a misspelt place":          {"maker: a, runs: hostd", rule, []string{`"p"`, "hosted"}},
		"a misspelt place in rule":  {"maker: a, runs: hosted", strings.Replace(rule, "hosted", "hostd", 1), []string{"rule 1", "hosted"}},
		"a rule without a country":  {"maker: a, runs: hosted", "raw_articles: {refuse: [{runs: [hosted]}]}", []string{"rule 1", "maker_country"}},
	} {
		path := lineupFile(t, "default: l\nlineups: {l: {extraction: p, judgement: p}}\nmakers: {a: {country: xx}, b: {country: yy}}\nprofiles: {p: {model: m, call: claude-command, "+tt.profile+"}}\n"+tt.rule)
		target, err := resolve(path, "", "p")
		if err != nil {
			t.Fatal(err)
		}
		err = target.CheckRestricted()
		if tt.want == nil {
			if err != nil {
				t.Errorf("%s: got %v", name, err)
			}
			continue
		}
		t.Run(name, func(t *testing.T) { wantError(t, err, tt.want...) })
	}
	_, err := resolve(lineupFile(t, "raw_articles: {refuse: [{country: xx}]}"), "", "p")
	wantError(t, err, "country")
	_, err = resolve(lineupFile(t, "raw_articles:\n  refuse:\n    -\n"), "", "p")
	wantError(t, err, "line 3: an item of a list is empty")
}

func TestResolveTarget_ExampleFile(t *testing.T) {
	useConfig(t, "providers: {my-server: {base_url: 'http://localhost:1'}}")
	for _, tier := range []string{"extraction", "judgement"} {
		if _, err := resolve("../../examples/lineup.yaml", tier, ""); err != nil {
			t.Error(err)
		}
	}
}

const takenOver = `
default: main
lineups:
  main:  {extraction: cmd, judgement: cmd, sort: big}
  spare: {extraction: big, judgement: big}
profiles:
  cmd: {maker: a, model: model-a, runs: maker, call: claude-command}
  big: {maker: b, model: model-b, runs: maker, call: claude-command}
makers: {a: {country: xx}, b: {country: yy}}
raw_articles: {refuse: [{maker_country: yy, runs: [maker]}]}
`

// lineupFrom writes a line-up file beside a folder base, which holds the one it takes over, and returns its path.
func lineupFrom(t *testing.T, taken, own string) string {
	t.Helper()
	path := lineupFile(t, own)
	base := filepath.Join(filepath.Dir(path), "base")
	if err := os.Mkdir(base, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "lineup.yaml"), []byte(taken), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFrom_TakesOverAndAdds(t *testing.T) {
	useConfig(t, "")
	l, err := LoadLineup(lineupFrom(t, takenOver, "from: base/lineup.yaml\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ use, prompt, model string }{{"", "", "model-a"}, {"spare", "", "model-b"}, {"", "sort", "model-b"}} {
		if target, err := l.Serve(tt.use, Served{Prompt: tt.prompt, Tier: "judgement"}); err != nil || target.Model != tt.model {
			t.Errorf("taken over, %v: got %+v, %v", tt, target, err)
		}
	}

	l, err = LoadLineup(lineupFrom(t, takenOver, `
from: base/lineup.yaml
lineups:
  main: {weigh: tuned}
  own:  {extraction: tuned, judgement: big, sort: cmd}
profiles:
  tuned: {maker: c, model: model-c, runs: maker, call: claude-command, settings: {effort: low}}
makers: {c: {country: yy}}
`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		use, prompt, model, lineup string
		isBarred                   bool
	}{
		{"", "weigh", "model-c", "main", true},
		{"", "other", "model-a", "main", false},
		{"", "sort", "model-b", "main", true},
		{"own", "other", "model-c", "own", true},
		{"own", "sort", "model-a", "own", false},
		{"spare", "weigh", "model-b", "spare", true},
	} {
		target, err := l.Serve(tt.use, Served{Prompt: tt.prompt, Tier: "extraction"})
		if err != nil || target.Model != tt.model || target.Lineup != tt.lineup {
			t.Errorf("%v: got %+v, %v", tt, target, err)
		} else if err := target.CheckRestricted(); (err != nil) != tt.isBarred {
			t.Errorf("%v: the rule taken over should hold, got %v", tt, err)
		}
	}
}

func TestFrom_Refusals(t *testing.T) {
	const from = "from: base/lineup.yaml\n"
	const noRule = "default: l\nlineups: {l: {extraction: p, judgement: p}}\nprofiles: {p: {model: m, call: claude-command}}\n"
	for name, tt := range map[string]struct {
		taken, own string
		want       []string
	}{
		"a profile again":             {takenOver, from + "profiles: {cmd: {maker: a, model: model-a, runs: maker, call: claude-command}}", []string{`profile "cmd" stands in `, "base/lineup.yaml"}},
		"a tier again":                {takenOver, from + "lineups: {main: {judgement: cmd}}", []string{`line-up "main", judgement stands in `}},
		"a prompt again":              {takenOver, from + "lineups: {main: {sort: cmd}}", []string{`line-up "main", sort stands in `}},
		"a form again":                {strings.Replace(takenOver, "sort: big", "sort.late: big", 1), from + "lineups: {main: {sort.late: big}}", []string{`line-up "main", sort.late stands in `}},
		"a form nobody serves":        {takenOver, from + "lineups: {main: {sort.late: none}}", []string{`line-up "main", sort.late: unknown profile "none"`}},
		"the default again":           {takenOver, from + "default: main", []string{"default stands in "}},
		"another default":             {takenOver, from + "default: spare", []string{"default stands in "}},
		"a maker again":               {takenOver, from + "makers: {b: {country: xx}}", []string{`maker "b" stands in `}},
		"the rule again":              {takenOver, from + "raw_articles: {refuse: [{maker_country: xx, runs: [maker]}]}", []string{"raw_articles stands in "}},
		"the rule emptied":            {takenOver, from + "raw_articles: {refuse: []}", []string{"raw_articles stands in "}},
		"a new line-up without tiers": {takenOver, from + "lineups: {own: {sort: cmd}}", []string{`line-up "own" must give a profile to extraction and to judgement`}},
		"a profile nobody has":        {takenOver, from + "lineups: {main: {weigh: none}}", []string{`line-up "main", weigh: unknown profile "none"`}},
		"a missing file":              {takenOver, "from: other/lineup.yaml", []string{"lineup.yaml: from: reading line-up: open ", "other/lineup.yaml"}},
		"a fault in the other file":   {strings.Replace(takenOver, "default: main", "default: x", 1), from, []string{"from: ", "base/lineup.yaml: default must name a line-up"}},
		"what only this file has":     {strings.Replace(takenOver, "judgement: cmd,", "judgement: own,", 1), from + "profiles: {own: {model: m, call: claude-command}}", []string{"base/lineup.yaml: ", `unknown profile "own"`}},
		"a chain":                     {"from: more.yaml\n" + noRule, from, []string{"base/lineup.yaml has a from itself, more.yaml"}},
		"a circle":                    {"from: top/lineup.yaml\n", from, []string{"base/lineup.yaml has a from itself, top/lineup.yaml"}},
		"a path upward":               {takenOver, "from: ../lineup.yaml\n", []string{`from: "../lineup.yaml" is no path of a project file: it leads out of `}},
		"itself":                      {takenOver, "from: lineup.yaml\n", []string{"lineup.yaml has a from itself, lineup.yaml"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := LoadLineup(lineupFrom(t, tt.taken, tt.own))
			wantError(t, err, tt.want...)
		})
	}
	if _, err := LoadLineup(lineupFrom(t, noRule, from+"raw_articles: {refuse: [{maker_country: xx, runs: [maker]}]}")); err != nil {
		t.Errorf("a rule that the other file lacks is no repeat: %v", err)
	}
}

func TestReferees_AreTwoModelsAndNoLineup(t *testing.T) {
	const file = `
default: main
lineups: {main: {extraction: small, judgement: big}, other: {extraction: small, judgement: small, weigh: twin}}
profiles:
  small:  {model: m-small, call: claude-command}
  big:    {model: m-big, call: claude-command}
  reader: {model: m-reader, call: claude-command}
  critic: {model: m-critic, call: claude-command}
  twin:   {model: m-critic, call: claude-command, settings: {effort: low}}
`
	l, err := LoadLineup(lineupFile(t, file+"referees: [reader, critic]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Serve("referees", Served{Tier: "judgement"}); err == nil || !strings.Contains(err.Error(), `no line-up "referees"`) {
		t.Errorf("as a line-up: got %v", err)
	}
	choices, err := l.Choices(Served{Prompt: "weigh", Tier: "judgement"}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range choices {
		if (c.Profile == "reader" || c.Profile == "critic") && c.Lineups != nil {
			t.Errorf("no line-up gives a prompt a referee, got %+v", c)
		}
	}
	if err := l.CheckContest("main"); err != nil {
		t.Error(err)
	}
	wantError(t, l.CheckContest("other"), `line-up "other" gives weigh to the profile twin`, "the referee critic is the same model: a referee never judges itself")

	for referees, want := range map[string]string{
		"[reader]":              "referees names exactly two profiles, not 1",
		"[]":                    "referees names exactly two profiles, not 0",
		"[reader, big, critic]": "referees names exactly two profiles, not 3",
		"[reader, none]":        `referees: unknown profile "none"`,
		"[twin, critic]":        "referees: both are the model m-critic",
	} {
		_, err := LoadLineup(lineupFile(t, file+"referees: "+referees+"\n"))
		wantError(t, err, want)
	}

	const own = "from: base/lineup.yaml\n"
	if l, err := LoadLineup(lineupFrom(t, file+"referees: [reader, critic]\n", own)); err != nil || len(l.Referees) != 2 {
		t.Errorf("taken over: got %v, %v", l, err)
	}
	if l, err := LoadLineup(lineupFrom(t, file, own+"referees: [reader, critic]\n")); err != nil || len(l.Referees) != 2 {
		t.Errorf("added: got %v, %v", l, err)
	}
	_, err = LoadLineup(lineupFrom(t, file+"referees: [reader, critic]\n", own+"referees: [reader, critic]\n"))
	wantError(t, err, "referees stands in ")
}

func TestLineup_Rates(t *testing.T) {
	useConfig(t, "")
	l, err := LoadLineup(lineupFile(t, `
default: main
lineups:
  main: {extraction: p, judgement: p}
profiles:
  p:
    model: m
    call: claude-command
    rates: {input: 4.0, cache_read: 0.2, cache_write: 5.0, output: 20.0}
`))
	if err != nil {
		t.Fatal(err)
	}
	r := l.ProfileRates("p")
	if r == nil {
		t.Fatal("expected rates on profile p")
	}
	// 1,000 uncached ($0.004) + 10,000 cache read ($0.002) + 2,000 cache write ($0.010) + 500 out ($0.010) + 500 thinking ($0.010, defaults to output) = $0.036
	if got := r.EstimateUSD(13000, 10000, 2000, 1000, 500); got < 0.035999 || got > 0.036001 {
		t.Errorf("EstimateUSD = %v, want 0.036", got)
	}
	_, err = LoadLineup(lineupFile(t, `
default: main
lineups:
  main: {extraction: p, judgement: p}
profiles:
  p:
    model: m
    call: claude-command
    rates: {input: -1, output: 10}
`))
	wantError(t, err, `profile "p": rates: input must be a number from zero up`)
}
