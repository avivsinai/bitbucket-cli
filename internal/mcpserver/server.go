// Package mcpserver implements bkt's Model Context Protocol server: a typed
// tool registry over the bbdc/bbcloud clients, serving one context frozen at
// startup. v1 is read-only and stdio-only.
package mcpserver

import (
	"context"
	"fmt"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/avivsinai/bitbucket-cli/internal/config"
	"github.com/avivsinai/bitbucket-cli/pkg/cmdutil"
)

// Snapshot is the frozen effective target resolved once at server startup.
// It is a deep copy: later config or credential edits require a server restart,
// and the working directory never influences it (resolution skips git-remote
// default detection). Cloud OAuth access tokens do not refresh after startup.
type Snapshot struct {
	ContextName  string
	Platform     string // "dc" or "cloud"
	HostLabel    string // key of the host entry in config.yml
	Host         config.Host
	DefaultScope string // DC project key or Cloud workspace
	DefaultRepo  string
}

// ResolveSnapshot resolves and freezes the served context. contextOverride
// selects a named context; empty means the active context (or env synthesis).
// An expired stored Cloud OAuth token is refreshed first, so that a restart
// recovers from token expiry.
func ResolveSnapshot(ctx context.Context, f *cmdutil.Factory, contextOverride string) (*Snapshot, error) {
	name, ctxCfg, host, err := cmdutil.ResolveContextStatic(f, contextOverride)
	if err != nil {
		return nil, err
	}
	if host.Kind != "dc" && host.Kind != "cloud" {
		return nil, fmt.Errorf("context host kind %q is not supported", host.Kind)
	}
	if err := cmdutil.RefreshExpiredCloudOAuth(ctx, host); err != nil {
		return nil, fmt.Errorf("refresh expired OAuth token: %w", err)
	}

	scope := ctxCfg.ProjectKey
	if host.Kind == "cloud" {
		scope = ctxCfg.Workspace
	}

	return &Snapshot{
		ContextName:  name,
		Platform:     host.Kind,
		HostLabel:    ctxCfg.Host,
		Host:         *host,
		DefaultScope: scope,
		DefaultRepo:  ctxCfg.DefaultRepo,
	}, nil
}

// New builds the MCP server for the given frozen snapshot. All registered
// tools are read-only in v1; addReadOnlyTool is the single registration path
// and stamps truthful annotations.
func New(snap *Snapshot, version string) (*mcp.Server, error) {
	backend, err := newPlatformBackend(snap)
	if err != nil {
		return nil, err
	}
	return newFullServer(snap, version, backend), nil
}

func newServer(snap *Snapshot, version string, backend platformBackend) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "bkt", Version: version}, nil)
	registry := newToolRegistry(server)
	registerBaseTools(registry, snap, backend)
	return server
}

func registerBaseTools(registry *toolRegistry, snap *Snapshot, backend platformBackend) {
	registerGetContext(registry, snap)
	registerRepositoryTools(registry, snap, backend)
	registerPullRequestListTools(registry, snap, backend)
}

func newFullServer(snap *Snapshot, version string, backend fullPlatformBackend) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "bkt", Version: version}, nil)
	registerFullTools(newToolRegistry(server), snap, backend)
	return server
}

func registerFullTools(registry *toolRegistry, snap *Snapshot, backend fullPlatformBackend) {
	registerBaseTools(registry, snap, backend)
	registerPullRequestDetailTools(registry, snap, backend)
}

// capabilities enumerates only discriminating platform features. Universal
// behavior is implied by the registered tool and is not repeated here.
func capabilities(snap *Snapshot) []string {
	if snap != nil && snap.Platform == "dc" {
		return []string{"my_prs.role.reviewer"}
	}
	return []string{}
}

// contextInfoSchema is the hand-frozen output contract for bkt_get_context.
// Inference from the struct would under-specify it (no platform enum, nullable
// capabilities), so the schema is explicit and golden-tested.
var contextInfoSchema = &jsonschema.Schema{
	Type:     "object",
	Required: []string{"platform", "host_label", "capabilities"},
	Properties: map[string]*jsonschema.Schema{
		"platform": {
			Type:        "string",
			Enum:        []any{"dc", "cloud"},
			Description: "the pinned Bitbucket platform",
		},
		"host_label": {
			Type:        "string",
			Description: "the bkt config host entry this server is pinned to",
		},
		"default_scope": {
			Type:        "string",
			Description: "default scope (DC project key or Cloud workspace) used when a tool call omits the repository locator",
		},
		"default_repo": {
			Type:        "string",
			Description: "default repository slug used when a tool call omits the repository locator",
		},
		"capabilities": {
			Type:        "array",
			Items:       &jsonschema.Schema{Type: "string"},
			Description: "platform feature identifiers this server supports",
		},
	},
}

type getContextArgs struct{}

func registerGetContext(registry *toolRegistry, snap *Snapshot) {
	addReadOnlyTool(registry, &mcp.Tool{
		Name: "bkt_get_context",
		Description: "Describe the Bitbucket target this server is pinned to: " +
			"platform (dc or cloud), host label, default repository scope/slug, " +
			"and the capabilities available here. Never returns credentials. " +
			"For Cloud OAuth, the access token is frozen at startup; restart the server after it expires.",
		OutputSchema: contextInfoSchema,
	}, toolDocumentation{
		Notes: []string{"Cloud OAuth access tokens are frozen at startup; after expiry, restart the MCP server."},
	}, func(ctx context.Context, req *mcp.CallToolRequest, args getContextArgs) (*mcp.CallToolResult, ContextInfo, error) {
		return nil, ContextInfo{
			Platform:     snap.Platform,
			HostLabel:    snap.HostLabel,
			DefaultScope: snap.DefaultScope,
			DefaultRepo:  snap.DefaultRepo,
			Capabilities: capabilities(snap),
		}, nil
	})
}
