package profiles

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	netx "github.com/dracula-q/protoM/apis/network"
	config "github.com/dracula-q/protoM/apis/profile"
)

// ImportProfileMode selects how imported server(s) are organized into profiles.
type ImportProfileMode string

const (
	// ImportModeAuto picks single_profile for 1 link, combined_profile for >1 links,
	// and json_profile for client JSON configs.
	ImportModeAuto             ImportProfileMode = ""
	ImportModeLibraryOnly      ImportProfileMode = "library_only"
	ImportModeSingleProfile    ImportProfileMode = "single_profile"
	ImportModeCombinedProfile  ImportProfileMode = "combined_profile"
	ImportModeProfilePerServer ImportProfileMode = "per_server"
	ImportModeJSONProfile      ImportProfileMode = "json_profile"
)

// LineValidationError reports a line-numbered, secret-redacted validation issue.
type LineValidationError struct {
	Line    int       `json:"line"`
	Code    ErrorCode `json:"code"`
	Field   string    `json:"field,omitempty"`
	Message string    `json:"message"`
}

func (e LineValidationError) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("line %d: %s: %s", e.Line, e.Code, e.Message)
	}
	if e.Field != "" {
		return fmt.Sprintf("%s (%s): %s", e.Code, e.Field, e.Message)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// PreviewServerItem describes one parsed server in an ImportPreview without exposing secrets.
type PreviewServerItem struct {
	Line                int    `json:"line"`
	Index               int    `json:"index"`
	Name                string `json:"name"`
	Address             string `json:"address"`
	DuplicateInInput    bool   `json:"duplicate_in_input,omitempty"`
	DuplicateOfServerID string `json:"duplicate_of_server_id,omitempty"`
	DuplicateOfName     string `json:"duplicate_of_name,omitempty"`
	AddressMatchID      string `json:"address_match_id,omitempty"`
}

// ImportPreview summarizes an in-memory import inspection before anything is saved.
type ImportPreview struct {
	Format           string                `json:"format"`
	Valid            bool                  `json:"valid"`
	PartialValid     bool                  `json:"partial_valid"`
	SuggestedMode    ImportProfileMode     `json:"suggested_mode"`
	ProfileName      string                `json:"profile_name,omitempty"`
	BalanceMode      string                `json:"balance_mode,omitempty"`
	BalanceActive    int                   `json:"balance_active,omitempty"`
	Failover         bool                  `json:"failover"`
	SOCKS5           string                `json:"socks5,omitempty"`
	HTTP             string                `json:"http,omitempty"`
	HasAuth          bool                  `json:"has_auth"`
	BlockQUIC        bool                  `json:"block_quic"`
	DisableUDP       bool                  `json:"disable_udp"`
	ExternalListen   bool                  `json:"external_listen"`
	NeedsExternalAck bool                  `json:"needs_external_ack"`
	PinRuleCount     int                   `json:"pin_rule_count,omitempty"`
	Servers          []PreviewServerItem   `json:"servers,omitempty"`
	NewServerCount   int                   `json:"new_server_count"`
	DuplicateCount   int                   `json:"duplicate_count"`
	Errors           []LineValidationError `json:"errors,omitempty"`
}

// BundleImportOptions configures PreviewImport and ImportBundle.
type BundleImportOptions struct {
	ProfileName          string            `json:"profile_name,omitempty"`
	Mode                 ImportProfileMode `json:"mode,omitempty"`
	BalanceMode          string            `json:"balance_mode,omitempty"`
	DefaultSOCKS5        string            `json:"default_socks5,omitempty"`
	AllowEmptySOCKS5     bool              `json:"allow_empty_socks5,omitempty"`
	AllowExternalListen  bool              `json:"allow_external_listen,omitempty"`
	AllowPartial         bool              `json:"allow_partial,omitempty"`
	SkipDuplicateServers bool              `json:"skip_duplicate_servers,omitempty"`
	SubscriptionID       string            `json:"subscription_id,omitempty"`
	ModeDefaults         ModeDefaults      `json:"mode_defaults"`
}

// BundleImportResult reports the library servers and profiles created by ImportBundle.
type BundleImportResult struct {
	Format            string        `json:"format"`
	AddedServers      []ServerMeta  `json:"added_servers,omitempty"`
	ReusedServers     []ServerMeta  `json:"reused_servers,omitempty"`
	CreatedProfiles   []ProfileMeta `json:"created_profiles,omitempty"`
	PrimaryProfileID  string        `json:"primary_profile_id,omitempty"`
	SkippedErrorLines int           `json:"skipped_error_lines,omitempty"`
}

type existingLibraryServerInfo struct {
	id      string
	name    string
	address string
	subID   string
	hash    [32]byte
}

type parsedBundleCandidate struct {
	preview         ImportPreview
	validLinks      []config.Link
	validLines      []int
	jsonCfg         *config.Client
	explicitName         string
	extraDefaultAct      string
	extraDefaultSrvID    string
	extraDefaultSrvName  string
	extraRules           []RouteRule
	extraSetIDs     []string
	extraApp        AppSplitConfig
}

type extendedClientImportJSON struct {
	Name               string             `json:"name,omitempty"`
	SOCKS5             string             `json:"socks5"`
	HTTP               string             `json:"http"`
	SOCKS5Auth         *config.SOCKS5Auth `json:"socks5_auth"`
	Links              []string           `json:"links"`
	Balance            config.Balance     `json:"balance"`
	BlockQUIC          *bool              `json:"block_quic"`
	DisableUDP         bool               `json:"disable_udp"`
	IdleReapSec        int                `json:"idle_reap_sec"`
	IdleJunkSec        int                `json:"idle_junk_sec"`
	Rotation           config.Rotation    `json:"rotation"`
	DefaultRouteAction     string             `json:"default_route_action,omitempty"`
	DefaultRouteServerID   string             `json:"default_route_server_id,omitempty"`
	DefaultRouteServerName string             `json:"default_route_server_name,omitempty"`
	RoutingRules           []RouteRule        `json:"routing_rules,omitempty"`
	RuleSetIDs         []string           `json:"rule_set_ids,omitempty"`
	AppSplit           AppSplitConfig     `json:"app_split,omitzero"`
}

func clearParsedCandidateSecrets(c *parsedBundleCandidate) {
	if c == nil {
		return
	}
	for i := range c.validLinks {
		clearLinkSecrets(&c.validLinks[i])
	}
	c.validLinks = nil
	if c.jsonCfg != nil {
		for i := range c.jsonCfg.Links {
			c.jsonCfg.Links[i] = ""
		}
		if c.jsonCfg.SOCKS5Auth != nil {
			c.jsonCfg.SOCKS5Auth.Username = ""
			c.jsonCfg.SOCKS5Auth.Password = ""
		}
		c.jsonCfg = nil
	}
}

// PreviewImportSyntax performs pure in-memory syntax validation and in-input duplicate
// detection with zero Store locking, zero disk I/O, and zero OS secret-store access (U2).
// All temporary parsed credentials are zeroed before returning.
func PreviewImportSyntax(raw []byte, opts BundleImportOptions) ImportPreview {
	cand := parseBundleCandidate(raw, opts, nil)
	prev := cand.preview
	clearParsedCandidateSecrets(&cand)
	return prev
}

// PreviewImportRaw inspects raw link(s) or client JSON in memory without a Store
// (detecting in-input duplicates and line-numbered redacted validation errors).
func PreviewImportRaw(raw []byte, opts BundleImportOptions) ImportPreview {
	return PreviewImportSyntax(raw, opts)
}

// PreviewImport inspects raw link(s) or client JSON against existing servers in s
// without writing anything to disk or mutating Store state. Uses persisted/cached
// non-secret server fingerprints so secret-store decryption is avoided on hot paths.
func (s *Store) PreviewImport(raw []byte, opts BundleImportOptions) ImportPreview {
	prev, err := s.PreviewImportContext(context.Background(), raw, opts)
	if err != nil {
		return PreviewImportSyntax(raw, opts)
	}
	return prev
}

// PreviewImportContext inspects raw link(s) or client JSON against existing servers in s
// with cancellation support, avoiding secret-store calls via cached non-secret fingerprints,
// and zeroing all temporary credentials even if ctx is canceled (U2).
func (s *Store) PreviewImportContext(ctx context.Context, raw []byte, opts BundleImportOptions) (ImportPreview, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ImportPreview{}, err
	}
	var existing []existingLibraryServerInfo
	if s != nil {
		var err error
		existing, err = s.snapshotServerIdentitiesForPreviewContext(ctx)
		if err != nil {
			return ImportPreview{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return ImportPreview{}, err
	}
	cand := parseBundleCandidate(raw, opts, existing)
	prev := cand.preview
	clearParsedCandidateSecrets(&cand)
	if err := ctx.Err(); err != nil {
		return ImportPreview{}, err
	}
	return prev, nil
}

func (s *Store) snapshotServerIdentitiesForPreview() []existingLibraryServerInfo {
	out, _ := s.snapshotServerIdentitiesForPreviewContext(context.Background())
	return out
}

func (s *Store) snapshotServerIdentitiesForPreviewContext(ctx context.Context) ([]existingLibraryServerInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	type fallbackServer struct {
		idx int
		srv ServerMeta
	}
	type fallbackLegacyProfile struct {
		meta ProfileMeta
	}

	s.mu.Lock()
	_ = s.refreshFromDiskSharedLocked()
	s.pruneIdentityCacheLocked(s.index.Servers)

	out := make([]existingLibraryServerInfo, 0, len(s.index.Servers))
	var needDecryptServers []fallbackServer
	for _, srv := range s.index.Servers {
		h, ok := s.serverIdentityHashFastLocked(srv)
		idx := len(out)
		out = append(out, existingLibraryServerInfo{
			id:      srv.ID,
			name:    srv.Name,
			address: srv.Address,
			subID:   srv.SubscriptionID,
			hash:    h,
		})
		if !ok && srv.BlobFile != "" && srv.SecretRef != "" {
			needDecryptServers = append(needDecryptServers, fallbackServer{idx: idx, srv: srv.Clone()})
		}
	}

	var legacyProfiles []fallbackLegacyProfile
	for _, p := range s.index.Profiles {
		if len(p.ServerIDs) > 0 || p.BlobFile == "" {
			continue
		}
		legacyProfiles = append(legacyProfiles, fallbackLegacyProfile{meta: p.Clone()})
	}
	backend := s.backend
	s.mu.Unlock()

	// Fallback decrypt ONLY for un-migrated legacy entries lacking IdentityHash,
	// checking ctx.Err() between each entry and never holding s.mu during slow OS calls.
	for _, item := range needDecryptServers {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s.mu.Lock()
		ct, rerr := s.readBlobLocked(item.srv.BlobFile)
		s.mu.Unlock()
		if rerr != nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		key, kerr := backend.Get(item.srv.SecretRef)
		if kerr != nil {
			continue
		}
		link, derr := decryptServerBlob(SchemaVersion, item.srv.ID, item.srv.SecretRef, key, ct)
		clear(key)
		if derr != nil {
			continue
		}
		h := serverIdentityKey(link)
		clearLinkSecrets(&link)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		out[item.idx].hash = h
		s.mu.Lock()
		s.cacheServerIdentityLocked(item.srv.ID, item.srv.SecretVer, h)
		s.mu.Unlock()
	}

	for _, lp := range legacyProfiles {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p := lp.meta
		s.mu.Lock()
		ct, rerr := s.readBlobLocked(p.BlobFile)
		s.mu.Unlock()
		if rerr != nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		key, kerr := backend.Get(p.SecretRef)
		if kerr != nil {
			continue
		}
		plain, derr := decryptProfileBlob(SchemaVersion, p.ID, p.SecretRef, key, ct)
		clear(key)
		if derr != nil {
			continue
		}
		cfg, cerr := config.ParseClientJSONWithOptions(plain, false)
		clear(plain)
		if cerr != nil {
			continue
		}
		links, lerr := cfg.Servers()
		if lerr != nil {
			continue
		}
		for i := range links {
			l := &links[i]
			out = append(out, existingLibraryServerInfo{
				id:      p.ID,
				name:    sanitizeServerDisplayName(l.Name, l.Server),
				address: l.Server,
				subID:   p.SubscriptionID,
				hash:    serverIdentityKey(*l),
			})
			clearLinkSecrets(l)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func lineNumberAtOffset(raw []byte, offset int64) int {
	if offset <= 0 {
		return 1
	}
	if int(offset) > len(raw) {
		offset = int64(len(raw))
	}
	return 1 + bytes.Count(raw[:offset], []byte{'\n'})
}

func checkNoDuplicateJSONKeysWithLine(raw []byte) (int, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var walk func() (int, error)
	walk = func() (int, error) {
		tok, err := dec.Token()
		if err != nil {
			return lineNumberAtOffset(raw, dec.InputOffset()), err
		}
		delim, ok := tok.(json.Delim)
		if !ok {
			return 0, nil
		}
		switch delim {
		case '{':
			var seen []string
			for dec.More() {
				keyTok, err := dec.Token()
				line := lineNumberAtOffset(raw, dec.InputOffset())
				if err != nil {
					return line, err
				}
				key, ok := keyTok.(string)
				if !ok {
					return line, fmt.Errorf("expected object key")
				}
				for _, prev := range seen {
					if strings.EqualFold(prev, key) {
						return line, fmt.Errorf("duplicate JSON key %q", SanitizeText(key))
					}
				}
				seen = append(seen, key)
				if l, err := walk(); err != nil {
					return l, err
				}
			}
			_, err := dec.Token()
			return lineNumberAtOffset(raw, dec.InputOffset()), err
		case '[':
			for dec.More() {
				if l, err := walk(); err != nil {
					return l, err
				}
			}
			_, err := dec.Token()
			return lineNumberAtOffset(raw, dec.InputOffset()), err
		}
		return 0, nil
	}
	return walk()
}

func parseBundleCandidate(raw []byte, opts BundleImportOptions, existing []existingLibraryServerInfo) parsedBundleCandidate {
	rawNoBOM := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	trimmed := bytes.TrimSpace(rawNoBOM)
	if len(trimmed) == 0 {
		return parsedBundleCandidate{
			preview: ImportPreview{
				Valid: false,
				Errors: []LineValidationError{{
					Line:    1,
					Code:    CodeEmpty,
					Field:   "input",
					Message: "profile input is empty",
				}},
			},
		}
	}

	allowExternal := opts.AllowExternalListen || opts.ModeDefaults.AllowExternalListen
	allowEmptySOCKS := opts.AllowEmptySOCKS5 || opts.ModeDefaults.AllowEmptySOCKS5
	subID := strings.TrimSpace(opts.SubscriptionID)

	matchDuplicate := func(link config.Link, seenInInput map[[32]byte]bool) (dupInInput bool, dupID, dupName, addrMatchID string) {
		h := serverIdentityKey(link)
		if seenInInput[h] {
			dupInInput = true
		}
		seenInInput[h] = true
		var emptyHash [32]byte
		for _, ex := range existing {
			if ex.subID == subID && h != emptyHash && ex.hash == h {
				dupID = ex.id
				dupName = ex.name
				break
			}
		}
		if dupID == "" {
			for _, ex := range existing {
				if strings.EqualFold(ex.address, link.Server) {
					addrMatchID = ex.id
					break
				}
			}
		}
		return
	}

	// JSON client / profile object.
	if trimmed[0] == '{' {
		leadingTrimmedBytes := bytes.IndexByte(rawNoBOM, '{')
		baseBytes := rawNoBOM
		if leadingTrimmedBytes < 0 {
			leadingTrimmedBytes = 0
		}

		if dupLine, dupErr := checkNoDuplicateJSONKeysWithLine(baseBytes[leadingTrimmedBytes:]); dupErr != nil {
			baseLine := 1 + bytes.Count(baseBytes[:leadingTrimmedBytes], []byte{'\n'})
			line := baseLine + dupLine - 1
			ve := classifyConfigError(dupErr, nil)
			return parsedBundleCandidate{
				preview: ImportPreview{
					Format:        "json",
					SuggestedMode: ImportModeJSONProfile,
					Errors: []LineValidationError{{
						Line:    line,
						Code:    ve.Code,
						Field:   ve.Field,
						Message: ve.Message,
					}},
				},
			}
		}

		var ext extendedClientImportJSON
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if derr := dec.Decode(&ext); derr != nil {
			line := 1 + bytes.Count(baseBytes[:leadingTrimmedBytes], []byte{'\n'}) + lineNumberAtOffset(trimmed, dec.InputOffset()) - 1
			var synErr *json.SyntaxError
			var typeErr *json.UnmarshalTypeError
			if errors.As(derr, &synErr) {
				line = 1 + bytes.Count(baseBytes[:leadingTrimmedBytes], []byte{'\n'}) + lineNumberAtOffset(trimmed, synErr.Offset) - 1
			} else if errors.As(derr, &typeErr) {
				line = 1 + bytes.Count(baseBytes[:leadingTrimmedBytes], []byte{'\n'}) + lineNumberAtOffset(trimmed, typeErr.Offset) - 1
			}
			ve := classifyConfigError(derr, nil)
			return parsedBundleCandidate{
				preview: ImportPreview{
					Format:        "json",
					SuggestedMode: ImportModeJSONProfile,
					Errors: []LineValidationError{{
						Line:    line,
						Code:    ve.Code,
						Field:   ve.Field,
						Message: ve.Message,
					}},
				},
			}
		}
		if len(bytes.Trim(trimmed[dec.InputOffset():], " \t\r\n")) != 0 {
			line := 1 + bytes.Count(baseBytes[:leadingTrimmedBytes], []byte{'\n'}) + lineNumberAtOffset(trimmed, dec.InputOffset()) - 1
			return parsedBundleCandidate{
				preview: ImportPreview{
					Format:        "json",
					SuggestedMode: ImportModeJSONProfile,
					Errors: []LineValidationError{{
						Line:    line,
						Code:    CodeInvalidJSON,
						Field:   "json",
						Message: "unexpected data after JSON object",
					}},
				},
			}
		}

		cfg := &config.Client{
			SOCKS5:      ext.SOCKS5,
			HTTP:        ext.HTTP,
			SOCKS5Auth:  ext.SOCKS5Auth,
			Links:       ext.Links,
			Balance:     ext.Balance,
			BlockQUIC:   ext.BlockQUIC,
			DisableUDP:  ext.DisableUDP,
			IdleReapSec: ext.IdleReapSec,
			IdleJunkSec: ext.IdleJunkSec,
			Rotation:    ext.Rotation,
		}

		var errs []LineValidationError
		var validLinks []config.Link
		var previewServers []PreviewServerItem
		seenInInput := make(map[[32]byte]bool)
		dupCount := 0
		newCount := 0

		for i, rawLink := range cfg.Links {
			l, perr := config.ParseLink(rawLink)
			if perr != nil {
				errs = append(errs, LineValidationError{
					Line:    findJSONLinkLine(rawNoBOM, i),
					Code:    CodeInvalidLink,
					Field:   fmt.Sprintf("links[%d]", i),
					Message: RedactError(perr),
				})
				continue
			}
			validLinks = append(validLinks, l)
			dupIn, dupID, dupName, addrID := matchDuplicate(l, seenInInput)
			if dupIn || dupID != "" {
				dupCount++
			} else {
				newCount++
			}
			previewServers = append(previewServers, PreviewServerItem{
				Line:                findJSONLinkLine(rawNoBOM, i),
				Index:               len(previewServers),
				Name:                sanitizeServerDisplayName(l.Name, l.Server),
				Address:             l.Server,
				DuplicateInInput:    dupIn,
				DuplicateOfServerID: dupID,
				DuplicateOfName:     dupName,
				AddressMatchID:      addrID,
			})
		}

		if len(errs) == 0 {
			if verr := cfg.ValidateWithOptions(!allowEmptySOCKS); verr != nil {
				ve := classifyConfigError(verr, cfg)
				errs = append(errs, LineValidationError{
					Line:    1,
					Code:    ve.Code,
					Field:   ve.Field,
					Message: ve.Message,
				})
			}
		}

		extListen := (cfg.SOCKS5 != "" && !netx.IsLoopbackListen(cfg.SOCKS5)) ||
			(cfg.HTTP != "" && !netx.IsLoopbackListen(cfg.HTTP))
		needsExtAck := extListen && !allowExternal
		if needsExtAck {
			if cfg.SOCKS5 != "" && !netx.IsLoopbackListen(cfg.SOCKS5) {
				errs = append(errs, LineValidationError{
					Line:    1,
					Code:    CodeExternalListen,
					Field:   "socks5",
					Message: fmt.Sprintf("socks5 listen address %q is not loopback; explicit approval is required", SanitizeText(cfg.SOCKS5)),
				})
			} else if cfg.HTTP != "" && !netx.IsLoopbackListen(cfg.HTTP) {
				errs = append(errs, LineValidationError{
					Line:    1,
					Code:    CodeExternalListen,
					Field:   "http",
					Message: fmt.Sprintf("http listen address %q is not loopback; explicit approval is required", SanitizeText(cfg.HTTP)),
				})
			}
		}

		profName := strings.TrimSpace(opts.ProfileName)
		if profName == "" {
			profName = strings.TrimSpace(ext.Name)
		}
		if profName == "" && len(previewServers) > 0 {
			profName = previewServers[0].Name
		}
		if profName == "" {
			profName = "protoM Profile"
		}
		profName = SanitizeText(profName)

		balMode := cfg.Balance.Mode
		if balMode == "" {
			if len(validLinks) == 1 {
				balMode = "single"
			} else {
				balMode = "site"
			}
		}

		prev := ImportPreview{
			Format:           "json",
			Valid:            len(validLinks) > 0 && len(errs) == 0,
			PartialValid:     false,
			SuggestedMode:    ImportModeJSONProfile,
			ProfileName:      profName,
			BalanceMode:      balMode,
			BalanceActive:    cfg.Balance.Active,
			Failover:         cfg.Balance.FailoverOn(),
			SOCKS5:           cfg.SOCKS5,
			HTTP:             cfg.HTTP,
			HasAuth:          cfg.SOCKS5Auth != nil,
			BlockQUIC:        cfg.QUICBlocked(),
			DisableUDP:       cfg.DisableUDP,
			ExternalListen:   extListen,
			NeedsExternalAck: needsExtAck,
			PinRuleCount:     len(cfg.Balance.Pin) + len(ext.RoutingRules),
			Servers:          previewServers,
			NewServerCount:   newCount,
			DuplicateCount:   dupCount,
			Errors:           errs,
		}
		return parsedBundleCandidate{
			preview:         prev,
			validLinks:      validLinks,
			jsonCfg:         cfg,
			explicitName:        profName,
			extraDefaultAct:     ext.DefaultRouteAction,
			extraDefaultSrvID:   ext.DefaultRouteServerID,
			extraDefaultSrvName: ext.DefaultRouteServerName,
			extraRules:          ext.RoutingRules,
			extraSetIDs:     ext.RuleSetIDs,
			extraApp:        ext.AppSplit,
		}
	}

	// Single-link or multi-line protom:// links.
	normalized := strings.ReplaceAll(string(rawNoBOM), "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	rawLines := strings.Split(normalized, "\n")

	var (
		validLinks     []config.Link
		validLines     []int
		previewServers []PreviewServerItem
		errs           []LineValidationError
		nonEmptyCount  int
	)
	seenInInput := make(map[[32]byte]bool)
	dupCount := 0
	newCount := 0

	for i, rawLine := range rawLines {
		lineNum := i + 1
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		nonEmptyCount++
		l, perr := config.ParseLink(line)
		if perr != nil {
			errs = append(errs, LineValidationError{
				Line:    lineNum,
				Code:    CodeInvalidLink,
				Field:   fmt.Sprintf("line %d", lineNum),
				Message: RedactError(perr),
			})
			continue
		}
		validLinks = append(validLinks, l)
		validLines = append(validLines, lineNum)
		dupIn, dupID, dupName, addrID := matchDuplicate(l, seenInInput)
		if dupIn || dupID != "" {
			dupCount++
		} else {
			newCount++
		}
		previewServers = append(previewServers, PreviewServerItem{
			Line:                lineNum,
			Index:               len(previewServers),
			Name:                sanitizeServerDisplayName(l.Name, l.Server),
			Address:             l.Server,
			DuplicateInInput:    dupIn,
			DuplicateOfServerID: dupID,
			DuplicateOfName:     dupName,
			AddressMatchID:      addrID,
		})
	}

	if nonEmptyCount == 0 {
		return parsedBundleCandidate{
			preview: ImportPreview{
				Valid: false,
				Errors: []LineValidationError{{
					Line:    1,
					Code:    CodeEmpty,
					Field:   "input",
					Message: "profile input is empty",
				}},
			},
		}
	}

	format := "link"
	suggested := ImportModeSingleProfile
	defaultBal := "single"
	if nonEmptyCount > 1 {
		format = "links"
		suggested = ImportModeCombinedProfile
		if len(validLinks) > 1 {
			defaultBal = "site"
		}
	}
	if bm := strings.ToLower(strings.TrimSpace(opts.BalanceMode)); bm == "single" || bm == "site" || bm == "random" {
		defaultBal = bm
	}

	socks5Addr := strings.TrimSpace(opts.DefaultSOCKS5)
	if socks5Addr == "" && !allowEmptySOCKS {
		socks5Addr = DefaultSOCKS5Listen
	}
	extListen := socks5Addr != "" && !netx.IsLoopbackListen(socks5Addr)
	needsExtAck := extListen && !allowExternal
	if needsExtAck {
		errs = append(errs, LineValidationError{
			Line:    1,
			Code:    CodeExternalListen,
			Field:   "socks5",
			Message: fmt.Sprintf("socks5 listen address %q is not loopback; explicit approval is required", SanitizeText(socks5Addr)),
		})
	}

	profName := SanitizeText(strings.TrimSpace(opts.ProfileName))
	if profName == "" && len(previewServers) > 0 {
		profName = previewServers[0].Name
	}
	if profName == "" {
		profName = "protoM Profile"
	}

	prev := ImportPreview{
		Format:           format,
		Valid:            len(validLinks) > 0 && len(errs) == 0,
		PartialValid:     len(validLinks) > 0 && len(errs) > 0 && !needsExtAck,
		SuggestedMode:    suggested,
		ProfileName:      profName,
		BalanceMode:      defaultBal,
		Failover:         true,
		BlockQUIC:        true,
		SOCKS5:           socks5Addr,
		ExternalListen:   extListen,
		NeedsExternalAck: needsExtAck,
		Servers:          previewServers,
		NewServerCount:   newCount,
		DuplicateCount:   dupCount,
		Errors:           errs,
	}

	return parsedBundleCandidate{
		preview:      prev,
		validLinks:   validLinks,
		validLines:   validLines,
		explicitName: profName,
	}
}

func findJSONLinkLine(raw []byte, linkIdx int) int {
	// Best-effort locate the Nth "protom://" occurrence for helpful line numbers on invalid links in JSON.
	lower := bytes.ToLower(raw)
	needle := []byte("protom://")
	pos := 0
	for count := 0; count <= linkIdx; count++ {
		idx := bytes.Index(lower[pos:], needle)
		if idx < 0 {
			return 1
		}
		abs := pos + idx
		if count == linkIdx {
			return 1 + bytes.Count(raw[:abs], []byte{'\n'})
		}
		pos = abs + len(needle)
	}
	return 1
}

// ImportBundle imports a single link, multi-line links, or full client JSON into
// the shared Server Library and optionally creates one or more Connection Profiles
// according to opts.Mode:
//   - ImportModeLibraryOnly: adds/reuses servers in the library without creating a profile.
//   - ImportModeSingleProfile (default for 1 link): creates 1 server + 1 "single" profile.
//   - ImportModeCombinedProfile (default for >1 links): creates 1 profile referencing all servers in order.
//   - ImportModeProfilePerServer: creates 1 "single" profile for each imported server.
//   - ImportModeJSONProfile (default for JSON): creates 1 profile preserving JSON balance mode, order, settings, and pin/routing rules.
func (s *Store) ImportBundle(raw []byte, opts BundleImportOptions) (BundleImportResult, error) {
	return s.ImportBundleContext(context.Background(), raw, opts)
}

// ImportBundleContext is the context-aware counterpart to ImportBundle. It checks
// ctx cancellation before committing, uses cached/persisted non-secret fingerprints
// to avoid decrypting all existing servers, and zeroes temporary credentials even on cancel (U2).
func (s *Store) ImportBundleContext(ctx context.Context, raw []byte, opts BundleImportOptions) (BundleImportResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return BundleImportResult{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return BundleImportResult{}, err
	}

	unlock, err := s.lockExclusive()
	if err != nil {
		return BundleImportResult{}, err
	}
	defer unlock()

	if err := ctx.Err(); err != nil {
		return BundleImportResult{}, err
	}

	if err := s.loadIndexLocked(); err != nil {
		return BundleImportResult{}, err
	}

	next := s.cloneIndexLocked()
	written, replaced, _, merr := s.migrateIndexToLibraryLocked(&next)
	if merr != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return BundleImportResult{}, merr
	}

	// Build existing server identity map using non-secret IdentityHash/cache first (no N secret-store calls!).
	s.pruneIdentityCacheLocked(next.Servers)
	existing := make([]existingLibraryServerInfo, 0, len(next.Servers))
	idByKey := make(map[serverLookupKey]string, len(next.Servers))
	srvByID := make(map[string]ServerMeta, len(next.Servers))
	for i := range next.Servers {
		if err := ctx.Err(); err != nil {
			s.rollbackSecretsAndBlobsLocked(written)
			return BundleImportResult{}, err
		}
		srv := next.Servers[i]
		srvByID[srv.ID] = srv
		var h [32]byte
		if hh, ok := s.serverIdentityHashLocked(srv); ok {
			h = hh
			if srv.IdentityHash == "" {
				// Backfill non-secret IdentityHash on disk as part of this commit.
				next.Servers[i].IdentityHash = formatServerIdentityHash(h)
				srv.IdentityHash = next.Servers[i].IdentityHash
				srvByID[srv.ID] = srv
			}
			k := serverLookupKey{subID: srv.SubscriptionID, hash: h}
			if _, ok := idByKey[k]; !ok {
				idByKey[k] = srv.ID
			}
		}
		existing = append(existing, existingLibraryServerInfo{
			id:      srv.ID,
			name:    srv.Name,
			address: srv.Address,
			subID:   srv.SubscriptionID,
			hash:    h,
		})
	}

	cand := parseBundleCandidate(raw, opts, existing)
	defer clearParsedCandidateSecrets(&cand)
	if err := ctx.Err(); err != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return BundleImportResult{}, err
	}
	prev := cand.preview

	if prev.NeedsExternalAck {
		s.rollbackSecretsAndBlobsLocked(written)
		first := prev.Errors[0]
		return BundleImportResult{}, &ValidationError{
			Code:    first.Code,
			Field:   first.Field,
			Message: first.Message,
		}
	}

	if len(prev.Errors) > 0 {
		if !prev.PartialValid || !opts.AllowPartial || prev.Format == "json" {
			s.rollbackSecretsAndBlobsLocked(written)
			if prev.PartialValid && !opts.AllowPartial {
				return BundleImportResult{}, fmt.Errorf("%w: %s", ErrPartialImportNeedsAck, prev.Errors[0].Error())
			}
			first := prev.Errors[0]
			return BundleImportResult{}, &ValidationError{
				Code:    first.Code,
				Field:   first.Field,
				Message: first.Message,
			}
		}
	}
	if len(cand.validLinks) == 0 {
		s.rollbackSecretsAndBlobsLocked(written)
		return BundleImportResult{}, &ValidationError{
			Code:    CodeEmpty,
			Field:   "input",
			Message: "no valid servers to import",
		}
	}

	mode := opts.Mode
	if mode == ImportModeAuto {
		mode = prev.SuggestedMode
	}
	switch mode {
	case ImportModeLibraryOnly, ImportModeSingleProfile, ImportModeCombinedProfile, ImportModeProfilePerServer, ImportModeJSONProfile:
	default:
		s.rollbackSecretsAndBlobsLocked(written)
		return BundleImportResult{}, &ValidationError{
			Code:    CodeInvalidConfig,
			Field:   "mode",
			Message: "invalid import profile mode",
		}
	}

	now := time.Now().UTC()
	subID := strings.TrimSpace(opts.SubscriptionID)
	var (
		addedServers   []ServerMeta
		reusedServers  []ServerMeta
		orderedIDs     []string
		orderedNames   []string
		nameToServerID = make(map[string]string)
		seenOrderedID  = make(map[string]bool)
	)

	for _, link := range cand.validLinks {
		if err := ctx.Err(); err != nil {
			s.rollbackSecretsAndBlobsLocked(written)
			return BundleImportResult{}, err
		}
		lk := serverLookupKey{subID: subID, hash: serverIdentityKey(link)}
		if existingID, dup := idByKey[lk]; dup {
			srvMeta := srvByID[existingID]
			if !opts.SkipDuplicateServers {
				if !seenOrderedID[srvMeta.ID] {
					seenOrderedID[srvMeta.ID] = true
					orderedIDs = append(orderedIDs, srvMeta.ID)
					orderedNames = append(orderedNames, srvMeta.Name)
				}
				reusedServers = append(reusedServers, srvMeta.Clone())
			}
			if link.Name != "" {
				nameToServerID[link.Name] = srvMeta.ID
			}
			continue
		}

		dispName := link.Name
		if len(cand.validLinks) == 1 && dispName == "" && strings.TrimSpace(opts.ProfileName) != "" {
			dispName = opts.ProfileName
		}
		srvMeta, wref, werr := s.writeNewServerEntryLocked(link, dispName, subID, nil, now)
		if werr != nil {
			s.rollbackSecretsAndBlobsLocked(written)
			return BundleImportResult{}, werr
		}
		written = append(written, wref)
		next.Servers = append(next.Servers, srvMeta)
		srvByID[srvMeta.ID] = srvMeta
		idByKey[lk] = srvMeta.ID

		addedServers = append(addedServers, srvMeta.Clone())
		seenOrderedID[srvMeta.ID] = true
		orderedIDs = append(orderedIDs, srvMeta.ID)
		orderedNames = append(orderedNames, srvMeta.Name)
		if link.Name != "" {
			nameToServerID[link.Name] = srvMeta.ID
		}
	}

	md := opts.ModeDefaults
	md.AllowExternalListen = md.AllowExternalListen || opts.AllowExternalListen
	md.AllowEmptySOCKS5 = md.AllowEmptySOCKS5 || opts.AllowEmptySOCKS5

	var createdProfiles []ProfileMeta

	appendProfile := func(spec ProfileSpec) (ProfileMeta, error) {
		if err := ctx.Err(); err != nil {
			return ProfileMeta{}, err
		}
		normSpec, serverNames, verr := validateAndNormalizeProfileSpec(spec, &next)
		if verr != nil {
			return ProfileMeta{}, verr
		}
		pid, gerr := newProfileID()
		if gerr != nil {
			return ProfileMeta{}, gerr
		}
		ver := uint64(1)
		var secretRef, blobFile string
		if normSpec.SOCKS5Auth != nil {
			var wref secretBlobRef
			secretRef, blobFile, wref, err = s.writeProfileAuthBlobLocked(pid, ver, normSpec.SOCKS5Auth)
			if err != nil {
				return ProfileMeta{}, err
			}
			written = append(written, wref)
		}
		pm := ProfileMeta{
			ID:                 pid,
			Name:               normSpec.Name,
			SubscriptionID:     normSpec.SubscriptionID,
			ServerCount:        len(normSpec.ServerIDs),
			ServerNames:        serverNames,
			ServerIDs:          normSpec.ServerIDs,
			BalanceMode:        normSpec.BalanceMode,
			BalanceActive:      normSpec.BalanceActive,
			Failover:           cloneBoolPtr(normSpec.Failover),
			SOCKS5:             normSpec.SOCKS5,
			HTTP:               normSpec.HTTP,
			BlockQUIC:          cloneBoolPtr(normSpec.BlockQUIC),
			DisableUDP:         normSpec.DisableUDP,
			IdleReapSec:        normSpec.IdleReapSec,
			IdleJunkSec:        normSpec.IdleJunkSec,
			Rotation:           cloneRotationPtr(normSpec.Rotation),
			ModeDefaults:       normSpec.ModeDefaults,
			DefaultRouteAction:     normSpec.DefaultRouteAction,
			DefaultRouteServerID:   normSpec.DefaultRouteServerID,
			DefaultRouteServerName: normSpec.DefaultRouteServerName,
			RoutingRules:           normSpec.RoutingRules,
			RuleSetIDs:         normSpec.RuleSetIDs,
			AppSplit:           normSpec.AppSplit,
			HasAuth:            normSpec.SOCKS5Auth != nil,
			SecretRef:          secretRef,
			SecretVer:          ver,
			BlobFile:           blobFile,
			CreatedAt:          now,
			UpdatedAt:          now,
		}
		next.Profiles = append(next.Profiles, pm.Clone())
		createdProfiles = append(createdProfiles, pm.Clone())
		return pm, nil
	}

	switch mode {
	case ImportModeLibraryOnly:
		// Only library server records requested.

	case ImportModeProfilePerServer:
		for i, sid := range orderedIDs {
			pName := orderedNames[i]
			if len(orderedIDs) == 1 && strings.TrimSpace(opts.ProfileName) != "" {
				pName = SanitizeText(strings.TrimSpace(opts.ProfileName))
			}
			if _, perr := appendProfile(ProfileSpec{
				Name:           pName,
				SubscriptionID: subID,
				ServerIDs:      []string{sid},
				BalanceMode:    "single",
				SOCKS5:         prev.SOCKS5,
				ModeDefaults:   md,
			}); perr != nil {
				s.rollbackSecretsAndBlobsLocked(written)
				return BundleImportResult{}, perr
			}
		}

	case ImportModeSingleProfile, ImportModeCombinedProfile:
		if len(orderedIDs) > 0 {
			balMode := prev.BalanceMode
			if mode == ImportModeSingleProfile && strings.TrimSpace(opts.BalanceMode) == "" {
				balMode = "single"
			}
			targetIDs := orderedIDs
			if mode == ImportModeSingleProfile && len(targetIDs) > 1 && prev.Format == "link" {
				targetIDs = targetIDs[:1]
			}
			if _, perr := appendProfile(ProfileSpec{
				Name:           cand.explicitName,
				SubscriptionID: subID,
				ServerIDs:      targetIDs,
				BalanceMode:    balMode,
				SOCKS5:         prev.SOCKS5,
				ModeDefaults:   md,
			}); perr != nil {
				s.rollbackSecretsAndBlobsLocked(written)
				return BundleImportResult{}, perr
			}
		}

	case ImportModeJSONProfile:
		if cand.jsonCfg == nil {
			// Fallback if caller requested json_profile on link input.
			if len(orderedIDs) > 0 {
				if _, perr := appendProfile(ProfileSpec{
					Name:           cand.explicitName,
					SubscriptionID: subID,
					ServerIDs:      orderedIDs,
					BalanceMode:    prev.BalanceMode,
					SOCKS5:         prev.SOCKS5,
					ModeDefaults:   md,
				}); perr != nil {
					s.rollbackSecretsAndBlobsLocked(written)
					return BundleImportResult{}, perr
				}
			}
			break
		}
		cfg := cand.jsonCfg
		var rules []RouteRule
		for _, site := range orderedPinSites(cfg.Balance.Pin) {
			targetID := nameToServerID[cfg.Balance.Pin[site]]
			rules = append(rules, pinEntryToRouteRule("", site, targetID, srvByID[targetID].Name))
		}
		rules = append(rules, slices.Clone(cand.extraRules)...)

		var rotPtr *config.Rotation
		if cfg.Rotation != (config.Rotation{}) {
			r := cfg.Rotation
			rotPtr = &r
		}
		balMode := cfg.Balance.Mode
		if balMode == "" && len(orderedIDs) == 1 {
			balMode = "single"
		}

		if len(orderedIDs) > 0 {
			if _, perr := appendProfile(ProfileSpec{
				Name:               cand.explicitName,
				SubscriptionID:     subID,
				ServerIDs:          orderedIDs,
				BalanceMode:        balMode,
				BalanceActive:      cfg.Balance.Active,
				Failover:           cloneBoolPtr(cfg.Balance.Failover),
				SOCKS5:             cfg.SOCKS5,
				HTTP:               cfg.HTTP,
				SOCKS5Auth:         cfg.SOCKS5Auth,
				BlockQUIC:          cloneBoolPtr(cfg.BlockQUIC),
				DisableUDP:         cfg.DisableUDP,
				IdleReapSec:        cfg.IdleReapSec,
				IdleJunkSec:        cfg.IdleJunkSec,
				Rotation:           rotPtr,
				ModeDefaults:       md,
				DefaultRouteAction:     cand.extraDefaultAct,
				DefaultRouteServerID:   cand.extraDefaultSrvID,
				DefaultRouteServerName: cand.extraDefaultSrvName,
				RoutingRules:           rules,
				RuleSetIDs:         slices.Clone(cand.extraSetIDs),
				AppSplit:           cand.extraApp.Clone(),
			}); perr != nil {
				s.rollbackSecretsAndBlobsLocked(written)
				return BundleImportResult{}, perr
			}
		}
	}

	// Never commit a partial bundle after the caller canceled the operation.
	if err := ctx.Err(); err != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return BundleImportResult{}, err
	}

	next.Revision++
	data, err := s.commitIndexLocked(next)
	if err != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return BundleImportResult{}, err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}
	s.cleanupSecretsAndBlobsLocked(replaced)

	res := BundleImportResult{
		Format:            prev.Format,
		AddedServers:      addedServers,
		ReusedServers:     reusedServers,
		CreatedProfiles:   createdProfiles,
		SkippedErrorLines: len(prev.Errors),
	}
	if len(createdProfiles) > 0 {
		res.PrimaryProfileID = createdProfiles[0].ID
	}
	return res, nil
}
