// Copyright (c) 2026 Lark Technologies Pte. Ltd.
// SPDX-License-Identifier: MIT

package wiki

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/larksuite/cli/internal/citation"
	"github.com/larksuite/cli/internal/cmdutil"
	"github.com/larksuite/cli/internal/envvars"
	"github.com/larksuite/cli/internal/httpmock"
)

func TestWikiNodeListCitations(t *testing.T) {
	got := wikiNodeListCitations(nil, map[string]interface{}{
		"nodes": []map[string]interface{}{
			{"node_token": "wik_node_1", "title": "Getting Started"},
			{"node_token": "wik_node_2", "title": "Architecture"},
		},
	})
	if len(got) != 2 {
		t.Fatalf("wikiNodeListCitations() = %#v, want 2 entries", got)
	}
	if got[0].SourceType != citation.SourceWiki || got[0].Title != "Getting Started" {
		t.Errorf("first source_type/title = %d %q", got[0].SourceType, got[0].Title)
	}
	if got[0].URL != "https://applink.feishu.cn/client/wiki/open?wikiToken=wik_node_1" {
		t.Errorf("first url = %q", got[0].URL)
	}
	if got[0].Title != "Getting Started" || got[1].Title != "Architecture" {
		t.Errorf("citation order/titles = %q, %q", got[0].Title, got[1].Title)
	}
	if got[0].PublishTime != "" || got[1].PublishTime != "" {
		t.Errorf("node-list citations must omit publish_time: %#v", got)
	}
}

func TestWikiNodeListCitationsTolerateUnexpectedPayload(t *testing.T) {
	for _, data := range []interface{}{
		"not a map",
		map[string]interface{}{},
		map[string]interface{}{"nodes": "not a list"},
		map[string]interface{}{"nodes": []interface{}{}},
	} {
		if got := wikiNodeListCitations(nil, data); got != nil {
			t.Errorf("wikiNodeListCitations(%#v) = %#v, want nil", data, got)
		}
	}
}

func TestWikiNodeListMountedExecuteEmitsCitations(t *testing.T) {
	t.Setenv("LARKSUITE_CLI_CONFIG_DIR", t.TempDir())
	t.Setenv(envvars.CliCitation, "1")

	factory, stdout, _, registry := cmdutil.TestFactory(t, wikiTestConfig())
	registry.Register(&httpmock.Stub{
		Method: "GET",
		URL:    "/open-apis/wiki/v2/spaces/7211568716812369922/nodes",
		Body: map[string]interface{}{
			"code": 0,
			"data": map[string]interface{}{
				"has_more":   true,
				"page_token": "next_page",
				"items": []interface{}{
					map[string]interface{}{
						"space_id":   "7211568716812369922",
						"node_token": "wik_node_1",
						"obj_token":  "docx_1",
						"obj_type":   "docx",
						"node_type":  "origin",
						"title":      "Getting Started",
					},
					map[string]interface{}{
						"space_id":   "7211568716812369922",
						"node_token": "wik_node_2",
						"obj_token":  "docx_2",
						"obj_type":   "docx",
						"node_type":  "origin",
						"title":      "Architecture",
					},
					map[string]interface{}{
						"space_id":  "7211568716812369922",
						"obj_token": "docx_without_node_token",
						"obj_type":  "docx",
						"node_type": "origin",
						"title":     "Missing Token",
					},
				},
			},
			"msg": "success",
		},
	})

	err := mountAndRunWiki(t, WikiNodeList, []string{
		"+node-list",
		"--space-id", "7211568716812369922",
		"--as", "bot",
	}, factory, stdout)
	if err != nil {
		t.Fatalf("mountAndRunWiki() error = %v", err)
	}

	var envelope struct {
		OK   bool `json:"ok"`
		Data struct {
			Nodes     []map[string]interface{} `json:"nodes"`
			HasMore   bool                     `json:"has_more"`
			PageToken string                   `json:"page_token"`
		} `json:"data"`
		Meta struct {
			Count int `json:"count"`
		} `json:"meta"`
		Citations []string `json:"citations"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
		t.Fatalf("unmarshal wiki envelope: %v\nstdout=%s", err, stdout.String())
	}
	if !envelope.OK {
		t.Fatalf("expected ok=true envelope, got stdout=%s", stdout.String())
	}
	if len(envelope.Data.Nodes) != 3 || envelope.Meta.Count != 3 {
		t.Fatalf("data/meta changed: nodes=%d count=%d", len(envelope.Data.Nodes), envelope.Meta.Count)
	}
	if !envelope.Data.HasMore || envelope.Data.PageToken != "next_page" {
		t.Fatalf("pagination changed: has_more=%v page_token=%q", envelope.Data.HasMore, envelope.Data.PageToken)
	}
	if len(envelope.Citations) != 2 {
		t.Fatalf("citations = %#v, want 2 entries (missing token dropped)", envelope.Citations)
	}
	if !strings.Contains(envelope.Citations[0], "wikiToken=wik_node_1") || !strings.Contains(envelope.Citations[1], "wikiToken=wik_node_2") {
		t.Errorf("citation order/urls = %q, %q", envelope.Citations[0], envelope.Citations[1])
	}
	if strings.Contains(stdout.String(), "<publish_time>") {
		t.Fatalf("node-list citation must omit publish_time: %s", stdout.String())
	}
}
