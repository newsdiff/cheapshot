package config

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/paths"
)

// Lineup is a line-up file. Lineups holds, for each line-up, the profile of each tier, prompt and form of a prompt it
// names, the last two by Served.Key.
type Lineup struct {
	Path     string                       `yaml:"-"`
	FromFile string                       `yaml:"from"`
	Default  string                       `yaml:"default"`
	Lineups  map[string]map[string]string `yaml:"lineups"`
	Profiles map[string]lineupProfile     `yaml:"profiles"`
	Makers   map[string]struct {
		Country string `yaml:"country"`
	} `yaml:"makers"`
	Restricted struct {
		Refuse []refusal `yaml:"refuse"`
	} `yaml:"raw_articles"`
	Referees []string `yaml:"referees"` // the two profiles that read what line-ups answered; no line-up themselves

	From  *Lineup  `yaml:"-"` // the file named by from, as it stands there; the fields above hold what it says too
	Named []string `yaml:"-"` // the prompts and forms that a line-up of this file names itself
}

var tiers = []string{"extraction", "judgement"}

// refusal matches a profile whose maker is of the country and whose model computes in one of the places.
type refusal struct {
	MakerCountry string   `yaml:"maker_country"`
	Runs         []string `yaml:"runs"`
}

// places are where a model can compute: its maker's service, a third party's servers, one's own host.
var places = []string{"maker", "hosted", "own"}

type lineupProfile struct {
	Maker      string         `yaml:"maker"`
	Model      string         `yaml:"model"`
	Runs       string         `yaml:"runs"`
	Call       string         `yaml:"call"`
	Connection string         `yaml:"connection"`
	Settings   map[string]any `yaml:"settings"`
	Rates      *Rates         `yaml:"rates"`
}

// Rates are the API-equivalent prices in USD for one million tokens of each kind.
// Unset cache_read or cache_write takes input; unset thinking takes output.
type Rates struct {
	Input      float64  `yaml:"input"`
	CacheRead  *float64 `yaml:"cache_read"`
	CacheWrite *float64 `yaml:"cache_write"`
	Output     float64  `yaml:"output"`
	Thinking   *float64 `yaml:"thinking"`
}

// ProfileRates returns the API-equivalent token rates of a profile, nil when none are set.
func (l *Lineup) ProfileRates(profile string) *Rates {
	if l == nil {
		return nil
	}
	p, ok := l.Profiles[profile]
	if !ok {
		return nil
	}
	return p.Rates
}

// EstimateUSD computes the API-equivalent cost in USD from total input (cached included) and total output (thinking included).
func (r *Rates) EstimateUSD(input, cacheRead, cacheWrite, output, thinking int) float64 {
	uncachedIn := max(0, input-cacheRead-cacheWrite)
	visibleOut := max(0, output-thinking)
	cacheReadRate := r.Input
	if r.CacheRead != nil {
		cacheReadRate = *r.CacheRead
	}
	cacheWriteRate := r.Input
	if r.CacheWrite != nil {
		cacheWriteRate = *r.CacheWrite
	}
	thinkingRate := r.Output
	if r.Thinking != nil {
		thinkingRate = *r.Thinking
	}
	return (float64(uncachedIn)*r.Input +
		float64(cacheRead)*cacheReadRate +
		float64(cacheWrite)*cacheWriteRate +
		float64(visibleOut)*r.Output +
		float64(thinking)*thinkingRate) / 1e6
}

const (
	CallClaude = "claude-command"
	CallAgy    = "agy-command"
)

// notSettings are the fields of a request that the runner or the connection fills.
var notSettings = []string{"max_tokens", "messages", "model", "response_format", "system"}

// notFlags are the flags of a command that are no setting: those the runner gives it, their other names, and those that
// would undo one, such as a second system prompt or a server outside the fence.
var notFlags = map[string][]string{
	CallClaude: {
		"agent", "append-system-prompt", "append-system-prompt-file", "fallback-model", "input-format", "json-schema",
		"mcp-config", "model", "no-session-persistence", "output-format", "plugin-dir", "plugin-url", "print",
		"setting-sources", "settings", "strict-mcp-config", "system-prompt", "system-prompt-file", "tools", "verbose",
	},
	CallAgy: {
		"agent", "disable-slash-commands", "i", "input-format", "json-schema", "model", "no-server", "output-format", "p",
		"print", "print-timeout", "prompt", "prompt-interactive", "remote-agent", "sandbox", "server", "settings",
	},
}

// flagName keeps out a name such as model=other, which would pass notFlags and still be that flag.
var flagName = regexp.MustCompile(`^[a-z][A-Za-z0-9-]*$`)

// Target is one profile of a line-up, ready to be called. Its Name and Model are the line-up's.
type Target struct {
	ResolvedConfig
	Maker    string
	Call     string
	Settings map[string]any // go into every request
	Lineup   string         // the name of the line-up that gave a prompt this profile
	lineup   *Lineup
}

// SettingsText is the one way the settings are written, in a stored answer's key and on a page; "" for none.
func (t *Target) SettingsText() string { return settingsText(t.Settings) }

func settingsText(settings map[string]any) string {
	if len(settings) == 0 {
		return ""
	}
	text, _ := json.Marshal(settings) // sorts the names; Lineup.check refused what cannot be written
	return string(text)
}

// Flags are the settings as a command is given them, by name.
func (t *Target) Flags() []string {
	var flags []string
	for _, name := range slices.Sorted(maps.Keys(t.Settings)) {
		given, _ := flag(name, t.Settings[name]) // Lineup.check refused what cannot be given
		flags = append(flags, given...)
	}
	return flags
}

func flag(name string, value any) ([]string, error) {
	text := ""
	switch value.(type) {
	case bool:
		if value == true {
			return []string{"--" + name}, nil
		}
	case string, int, float64:
		text = fmt.Sprint(value)
	}
	if text == "" || strings.HasPrefix(text, "-") { // a command could read the second as its next flag
		return nil, fmt.Errorf("%s must be a text or a number that does not begin with '-', or true for a flag without a value", name)
	}
	return []string{"--" + name, text}, nil
}

// Served is what a line-up gives a profile to: a form of a prompt, or a call without a prompt, which has a tier alone.
type Served struct{ Prompt, Form, Tier string }

// Key is the name of the form in a line-up; without a form, that of the prompt.
func (s Served) Key() string {
	if s.Form == "" {
		return s.Prompt
	}
	return s.Prompt + "." + s.Form
}

// Serve returns the profile that the line-up named use, the default one for "", gives a form: by the form's name, else by
// the prompt's, else by its tier.
func (l *Lineup) Serve(use string, to Served) (*Target, error) {
	if err := checkTier(to.Tier); err != nil {
		return nil, err
	}
	use = cmp.Or(use, l.Default)
	if l.Lineups[use] == nil {
		return nil, fmt.Errorf("%s has no line-up %q (it has: %s)", l.Path, use, names(l.Lineups))
	}
	target, err := l.Target(l.given(use, to))
	if err != nil {
		return nil, err
	}
	target.Lineup = use
	return target, nil
}

func (l *Lineup) given(use string, to Served) (profile string) {
	given := l.Lineups[use]
	return cmp.Or(given[to.Key()], given[to.Prompt], given[to.Tier])
}

func (l *Lineup) Target(profile string) (*Target, error) {
	target, err := l.Stored(profile)
	if err != nil {
		return nil, err
	}
	p := l.Profiles[profile]
	rc, err := resolveCall(&p)
	if err != nil {
		return nil, fmt.Errorf("profile %q: %w", profile, err)
	}
	rc.Name, rc.Model = profile, p.Model
	target.ResolvedConfig = *rc
	return target, nil
}

// Stored is a profile whose stored answers are read and which is not called: this machine may lack its connection or
// key.
func (l *Lineup) Stored(profile string) (*Target, error) {
	p, err := l.profile(profile)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", l.Path, err)
	}
	return &Target{ResolvedConfig: ResolvedConfig{Name: profile, Model: p.Model}, Maker: p.Maker, Call: p.Call, Settings: p.Settings, lineup: l}, nil
}

func (l *Lineup) profile(name string) (*lineupProfile, error) {
	p, ok := l.Profiles[name]
	if !ok {
		return nil, fmt.Errorf("unknown profile %q (there are: %s)", name, names(l.Profiles))
	}
	if p.Model == "" {
		return nil, fmt.Errorf("profile %q names no model", name)
	}
	return &p, nil
}

// order returns the names of the line-ups, the default one first, the others by name.
func (l *Lineup) order() []string {
	others := slices.DeleteFunc(slices.Sorted(maps.Keys(l.Lineups)), func(name string) bool { return name == l.Default })
	return append([]string{l.Default}, others...)
}

// Prompts returns every name beside the tiers that a line-up gives a profile to, of a prompt or of a form.
func (l *Lineup) Prompts() []string {
	found := make(map[string]bool)
	for _, given := range l.Lineups {
		for name := range given {
			if !slices.Contains(tiers, name) {
				found[name] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(found))
}

// Columns returns every profile: those of the line-ups in the line-ups' order, then the others by name.
func (l *Lineup) Columns() []string {
	var all []string
	for _, name := range l.order() {
		for _, given := range append(slices.Clone(tiers), l.Prompts()...) {
			all = append(all, l.Lineups[name][given])
		}
	}
	return distinct(append(all, slices.Sorted(maps.Keys(l.Profiles))...))
}

// distinct drops "" and all but the first of each name.
func distinct(all []string) []string {
	var once []string
	for _, name := range all {
		if name != "" && !slices.Contains(once, name) {
			once = append(once, name)
		}
	}
	return once
}

// Choice is one profile, as it stands to one form of a prompt.
type Choice struct {
	Profile, Model, Maker, Settings string

	Lineups   []string // those that give the form this profile
	IsLeftOut bool     // a rule refuses the profile the restricted input
}

// Choices returns every profile: the one the default line-up gives the form first, then those of the other line-ups
// in the line-ups' order, then those no line-up gives it, by name. A profile whose rule cannot be applied is not left
// out: CheckRestricted refuses it.
func (l *Lineup) Choices(to Served, isRestricted bool) ([]Choice, error) {
	if err := checkTier(to.Tier); err != nil {
		return nil, err
	}
	lineups := make(map[string][]string)
	var profiles []string
	for _, name := range l.order() {
		profile := l.given(name, to)
		lineups[profile] = append(lineups[profile], name)
		profiles = append(profiles, profile)
	}
	var choices []Choice
	for _, name := range distinct(append(profiles, slices.Sorted(maps.Keys(l.Profiles))...)) {
		p := l.Profiles[name]
		choices = append(choices, Choice{
			Profile: name, Model: p.Model, Maker: p.Maker, Settings: settingsText(p.Settings), Lineups: lineups[name],
			IsLeftOut: isRestricted && errors.Is(l.checkRestricted(name), errBarred),
		})
	}
	return choices, nil
}

// CheckRestricted refuses a target that may not be given restricted input. A rule that cannot be applied, for want
// of a word in the line-up or by a misspelt one, refuses too: passed over, it would let everything through.
func (t *Target) CheckRestricted() error { return t.lineup.checkRestricted(t.Name) }

var errBarred = errors.New("refused")

func (l *Lineup) checkRestricted(profile string) error {
	rules := l.Restricted.Refuse
	if len(rules) == 0 {
		return errors.New("the step reads restricted input and the line-up has no rule for it (raw_articles: refuse)")
	}
	p := l.Profiles[profile]
	country := l.Makers[p.Maker].Country
	if country == "" || !slices.Contains(places, p.Runs) {
		return fmt.Errorf("profile %q: the rule raw_articles needs its maker, with a country under makers, and runs, one of %s",
			profile, strings.Join(places, ", "))
	}
	for i, rule := range rules {
		isUnknown := func(place string) bool { return !slices.Contains(places, place) }
		if rule.MakerCountry == "" || len(rule.Runs) == 0 || slices.ContainsFunc(rule.Runs, isUnknown) {
			return fmt.Errorf("raw_articles: refuse: rule %d needs maker_country and runs, a list out of %s", i+1, strings.Join(places, ", "))
		}
		if strings.EqualFold(rule.MakerCountry, country) && slices.Contains(rule.Runs, p.Runs) {
			return fmt.Errorf("profile %q is %w: the step reads restricted input, and the line-up's rule raw_articles refuses {maker_country: %s, runs: [%s]}",
				profile, errBarred, rule.MakerCountry, strings.Join(rule.Runs, ", "))
		}
	}
	return nil
}

func LoadLineup(path string) (*Lineup, error) {
	l, err := readLineup(path)
	if err != nil {
		return nil, err
	}
	l.Named = l.Prompts()
	if l.FromFile != "" {
		err = l.takeOver()
	}
	if err == nil {
		err = l.check()
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return l, nil
}

func readLineup(path string) (*Lineup, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("reading line-up: %w", err)
	}
	l := Lineup{Path: path}
	if err := jsonl.DecodeYAML(data, &l); err != nil {
		return nil, fmt.Errorf("parsing line-up %s: %w", path, err)
	}
	return &l, nil
}

// takeOver adds what the file named by from says. Nothing of it may be written again, so that each fact stands in one
// file.
func (l *Lineup) takeOver() error {
	path, err := paths.Named(l.Path, l.FromFile)
	if err != nil {
		return fmt.Errorf("from: %w", err)
	}
	from, err := readLineup(path)
	switch {
	case err != nil:
		return fmt.Errorf("from: %w", err)
	case from.FromFile != "":
		return fmt.Errorf("from: %s has a from itself, %s: a file that is taken over must say everything itself", path, from.FromFile)
	}
	if err := from.check(); err != nil {
		return fmt.Errorf("from: %s: %w", path, err)
	}
	again := func(what string) error {
		return fmt.Errorf("%s stands in %s, which from takes over: it may not be repeated or changed here", what, path)
	}

	if l.Default != "" {
		return again("default")
	}
	l.Default = from.Default
	switch {
	case l.Restricted.Refuse == nil:
		l.Restricted = from.Restricted
	case from.Restricted.Refuse != nil:
		return again("raw_articles")
	}
	switch {
	case l.Referees == nil:
		l.Referees = from.Referees
	case from.Referees != nil:
		return again("referees")
	}
	var twice string
	if l.Profiles, twice = joined(from.Profiles, l.Profiles); twice != "" {
		return again(fmt.Sprintf("profile %q", twice))
	}
	if l.Makers, twice = joined(from.Makers, l.Makers); twice != "" {
		return again(fmt.Sprintf("maker %q", twice))
	}
	all := maps.Clone(from.Lineups)
	for _, name := range slices.Sorted(maps.Keys(l.Lineups)) {
		if all[name], twice = joined(from.Lineups[name], l.Lineups[name]); twice != "" {
			return again(fmt.Sprintf("line-up %q, %s", name, twice))
		}
	}
	l.Lineups, l.From = all, from
	return nil
}

// joined returns the entries of both, or the first name, in order, that both have.
func joined[V any](taken, own map[string]V) (all map[string]V, twice string) {
	all = make(map[string]V)
	maps.Copy(all, taken)
	for _, name := range slices.Sorted(maps.Keys(own)) {
		if _, ok := taken[name]; ok {
			return nil, name
		}
		all[name] = own[name]
	}
	return all, ""
}

func (l *Lineup) check() error {
	for _, name := range slices.Sorted(maps.Keys(l.Lineups)) {
		given := l.Lineups[name]
		for _, tier := range tiers {
			if given[tier] == "" {
				return fmt.Errorf("line-up %q must give a profile to %s (it has: %s)", name, strings.Join(tiers, " and to "), names(given))
			}
		}
		for _, served := range slices.Sorted(maps.Keys(given)) {
			if _, err := l.profile(given[served]); err != nil {
				return fmt.Errorf("line-up %q, %s: %w", name, served, err)
			}
		}
	}
	if l.Lineups[l.Default] == nil {
		return fmt.Errorf("default must name a line-up, not %q (there are: %s)", l.Default, names(l.Lineups))
	}
	for _, name := range slices.Sorted(maps.Keys(l.Profiles)) {
		p := l.Profiles[name]
		if err := p.checkSettings(); err != nil {
			return fmt.Errorf("profile %q: settings: %w", name, err)
		}
		if err := p.checkRates(); err != nil {
			return fmt.Errorf("profile %q: rates: %w", name, err)
		}
	}
	return l.checkReferees()
}

func (p *lineupProfile) checkRates() error {
	if p.Rates == nil {
		return nil
	}
	check := func(name string, v float64) error {
		if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("%s must be a number from zero up, not %v", name, v)
		}
		return nil
	}
	for _, one := range []struct {
		name string
		val  *float64
	}{
		{"input", &p.Rates.Input},
		{"cache_read", p.Rates.CacheRead},
		{"cache_write", p.Rates.CacheWrite},
		{"output", &p.Rates.Output},
		{"thinking", p.Rates.Thinking},
	} {
		if one.val != nil {
			if err := check(one.name, *one.val); err != nil {
				return err
			}
		}
	}
	return nil
}

func (l *Lineup) checkReferees() error {
	if l.Referees == nil {
		return nil
	}
	if len(l.Referees) != 2 {
		return fmt.Errorf("referees names exactly two profiles, not %d", len(l.Referees))
	}
	var models []string
	for _, name := range l.Referees {
		p, err := l.profile(name)
		if err != nil {
			return fmt.Errorf("referees: %w", err)
		}
		if slices.Contains(models, p.Model) {
			return fmt.Errorf("referees: both are the model %s, and one that agrees with itself says nothing: name two models", p.Model)
		}
		models = append(models, p.Model)
	}
	return nil
}

// CheckContest refuses a line-up that a referee serves: a referee never judges itself. It is told by its model too,
// which another profile may name.
func (l *Lineup) CheckContest(lineup string) error {
	for _, served := range slices.Sorted(maps.Keys(l.Lineups[lineup])) {
		if referee := l.RefereeOf(l.Lineups[lineup][served], l.Profiles[l.Lineups[lineup][served]].Model); referee != "" {
			return fmt.Errorf("%s: line-up %q gives %s to the profile %s, and the referee %s is the same model: a referee never judges itself", l.Path, lineup, served, l.Lineups[lineup][served], referee)
		}
	}
	return nil
}

// RefereeOf returns the referee that a profile, or the model it names, is, "" for none.
func (l *Lineup) RefereeOf(profile, model string) string {
	for _, referee := range l.Referees {
		if referee == profile || l.Profiles[referee].Model == model {
			return referee
		}
	}
	return ""
}

func (p *lineupProfile) checkSettings() error {
	if p.Settings == nil {
		return nil
	}
	if isCommand(p.Call) {
		return p.checkFlags()
	}
	for _, name := range notSettings {
		if _, ok := p.Settings[name]; ok {
			return fmt.Errorf("%s is no setting: the runner fills it, max_tokens from the connection", name)
		}
	}
	if given, ok := p.Settings["output_config"]; ok {
		fields, isObject := given.(map[string]any)
		if !isObject {
			return errors.New("output_config must hold fields: the runner adds format to them")
		}
		if _, ok := fields["format"]; ok {
			return errors.New("output_config.format is no setting: the runner fills it")
		}
	}
	_, err := json.Marshal(p.Settings)
	return err
}

func (p *lineupProfile) checkFlags() error {
	for _, name := range slices.Sorted(maps.Keys(p.Settings)) {
		if !flagName.MatchString(name) {
			return fmt.Errorf("%q is no name of a flag: write it without dashes before it", name)
		}
		if slices.Contains(notFlags[p.Call], name) {
			return fmt.Errorf("%s is no setting of %s: the runner gives that flag itself, or one that it would undo", name, p.Call)
		}
		if _, err := flag(name, p.Settings[name]); err != nil {
			return err
		}
	}
	return nil
}

func checkTier(tier string) error {
	if !slices.Contains(tiers, tier) {
		return fmt.Errorf("unknown tier %q (there are: %s)", tier, strings.Join(tiers, ", "))
	}
	return nil
}

func resolveCall(p *lineupProfile) (*ResolvedConfig, error) {
	format := "openai"
	switch p.Call {
	case CallClaude, CallAgy:
		if p.Connection != "" {
			return nil, fmt.Errorf("%s runs on this machine and takes no connection: its concurrency and timeout stand under %s in the providers of the configuration", p.Call, p.Call)
		}
		cfg, err := LoadConfig()
		if err != nil {
			return nil, err
		}
		rc := &ResolvedConfig{}
		applyProfile(rc, cfg, p.Call)
		applyDefaultBounds(rc)
		rc.LateTrace = int64(cmp.Or(cfg.LateTraceMB, defaultLateTraceMB) * 1e6)
		return rc, nil
	case "openai-service", "openai-compatible":
	case "anthropic-service":
		format = "anthropic"
	default:
		return nil, fmt.Errorf("unknown call %q (use %s, %s, openai-service, openai-compatible or anthropic-service)", p.Call, CallClaude, CallAgy)
	}

	if p.Connection == "" {
		return nil, fmt.Errorf("%s needs a connection", p.Call)
	}
	cfg, err := LoadConfig()
	if err != nil {
		return nil, err
	}
	rc, err := resolveConnection(cfg, p.Connection)
	if err != nil {
		return nil, fmt.Errorf("connection: %w", err)
	}
	if rc.APIKey == "" && p.Call != "openai-compatible" {
		return nil, fmt.Errorf("connection %q has no API key, which %s needs; set api_key_env in it", p.Connection, p.Call)
	}
	if len(cfg.Providers[p.Connection].ExtraBody) > 0 {
		return nil, fmt.Errorf("connection %q sets extra_body, which changes the answers and which neither a stored answer nor a ranking page would show: write it in the line-up file, as settings of the profile", p.Connection)
	}
	if rc.MaxTokens == nil && format == "anthropic" {
		return nil, fmt.Errorf("connection %q sets no max_tokens, which the anthropic format needs", p.Connection)
	}
	rc.Format = format
	return rc, nil
}
