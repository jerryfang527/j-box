package syncclient

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"jbox/internal/collector"
	"jbox/internal/engine"
	"jbox/internal/storage"
)

// ErrNoNodesInBackup is returned when an imported backup contains zero proxy
// nodes (typically because the user unchecked "包含订阅和节点" when exporting).
var ErrNoNodesInBackup = errors.New("导出的配置文件中不含节点，请在路由器「导出与导入」中勾选「包含订阅和节点」后重新导出")

// backupEnvelope mirrors the JSON emitted by GET /api/jbox/backup on the
// J-Box panel as well as a direct ClientSyncBundle payload.
type backupEnvelope struct {
	Format          string                                 `json:"format"`
	Version         int                                    `json:"version"`
	SchemaVersion   int                                    `json:"schemaVersion"`
	ExportedAt      string                                 `json:"exportedAt"`
	RouterID        string                                 `json:"routerId"`
	RouterName      string                                 `json:"routerName"`
	Profile         json.RawMessage                        `json:"profile"`
	Storage         map[string]string                      `json:"storage"`
	Selections      map[string]string                      `json:"selections"`
	Subscriptions   []storage.Subscription                 `json:"subscriptions"`
	Nodes           []storage.Node                         `json:"nodes"`
	Groups          []json.RawMessage                      `json:"groups"`
	UnlockSnapshots map[string][]collector.NodeUnlockBadge `json:"unlockSnapshots,omitempty"`
}

// ParseOfflineBundle converts either a J-Box panel backup JSON
// (`format: "jbox-backup"`, from GET /api/jbox/backup) or a raw
// ClientSyncBundle JSON into a normalized ClientSyncBundle ready for
// configgen.BuildClientConfig.
func ParseOfflineBundle(data []byte) (*collector.ClientSyncBundle, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, errors.New("配置文件内容为空")
	}

	var env backupEnvelope
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return nil, fmt.Errorf("配置文件不是有效的 JSON: %w", err)
	}

	isBackup := strings.EqualFold(strings.TrimSpace(env.Format), "jbox-backup")
	isBundle := env.SchemaVersion > 0 && (len(env.Profile) > 0 || len(env.Nodes) > 0)
	if !isBackup && !isBundle {
		return nil, errors.New("无法识别的配置格式，请选择 J-Box 面板导出的 .json 备份文件")
	}

	if len(env.Nodes) == 0 {
		return nil, ErrNoNodesInBackup
	}

	prof := parseProfileWithDefaults(env.Profile)
	selections := map[string]string{}
	if rawSel := strings.TrimSpace(env.Storage["__internal_proxy_selections"]); rawSel != "" {
		_ = json.Unmarshal([]byte(rawSel), &selections)
	}
	for k, v := range prof.Selections {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			selections[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	for k, v := range env.Selections {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			selections[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	if len(selections) > 0 {
		prof.Selections = selections
	}
	groups := parseGroups(env.Groups)

	subs := env.Subscriptions
	if subs == nil {
		subs = []storage.Subscription{}
	}

	exportedAt := strings.TrimSpace(env.ExportedAt)
	if exportedAt == "" {
		exportedAt = time.Now().UTC().Format(time.RFC3339)
	}
	routerID := strings.TrimSpace(env.RouterID)
	if routerID == "" {
		routerID = "offline"
	}
	routerName := strings.TrimSpace(env.RouterName)
	if routerName == "" {
		routerName = "离线导入"
	}
	schemaVer := env.SchemaVersion
	if schemaVer <= 0 {
		schemaVer = 1
	}

	return &collector.ClientSyncBundle{
		SchemaVersion:   schemaVer,
		ExportedAt:      exportedAt,
		RouterID:        routerID,
		RouterName:      routerName,
		Profile:         prof,
		Selections:      selections,
		Subscriptions:   subs,
		Nodes:           env.Nodes,
		Groups:          groups,
		UnlockSnapshots: env.UnlockSnapshots,
	}, nil
}

// parseProfileWithDefaults overlays raw profile JSON onto engine.DefaultProfile
// and strips router-only controller credentials.
func parseProfileWithDefaults(raw json.RawMessage) engine.Profile {
	def := engine.DefaultProfile()
	p := def
	if len(bytes.TrimSpace(raw)) > 0 && string(bytes.TrimSpace(raw)) != "null" {
		_ = json.Unmarshal(raw, &p)
	}
	if len(p.Routing.Policies) == 0 {
		p.Routing.Policies = def.Routing.Policies
	}
	// Never carry over the router's Clash controller secret into a client profile.
	p.ControllerSec = ""
	return p
}

// parseGroups decodes the raw group entries emitted by HandleBackupExport
// (which may omit "enabled" or carry extra raw fields) into storage.Group
// values matching storage.Store.ListGroups semantics.
func parseGroups(rawList []json.RawMessage) []storage.Group {
	if len(rawList) == 0 {
		return []storage.Group{}
	}
	out := make([]storage.Group, 0, len(rawList))
	for _, raw := range rawList {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			continue
		}
		g := storage.Group{Enabled: true}
		if err := json.Unmarshal(trimmed, &g); err != nil {
			continue
		}
		if g.Outbounds == nil {
			g.Outbounds = []string{}
		}
		if g.Members == nil {
			g.Members = []string{}
		}
		if g.Keywords == nil {
			g.Keywords = []string{}
		}
		if g.Kind == "" && (g.Type == "direct" || g.Type == "block") {
			g.Kind = g.Type
		}
		if g.Dynamic && g.Mode == "" {
			g.Mode = "dynamic"
		}
		var rawMap map[string]any
		if json.Unmarshal(trimmed, &rawMap) == nil {
			g.Raw = rawMap
		}
		out = append(out, g)
	}
	return out
}
