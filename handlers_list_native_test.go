package main

import (
	"encoding/json"
	"testing"

	waBinary "go.mau.fi/whatsmeow/binary"
)

func TestBuildNativeFlowListMessageMultiSection(t *testing.T) {
	req := listSendInput{
		Phone:      "6287865022330",
		Desc:       "Pick a template",
		ButtonText: "Open options",
		TopText:    "Campaigns",
		FooterText: "Powered by Wazzapi",
		Sections: []listSectionInput{
			{
				Title: "Templates",
				Rows: []listItemInput{
					{Title: "Flash Sale", RowId: "promo_flash", Description: "Short promo"},
					{Title: "Launch", ID: "promo_launch", DescriptionAlt: "Product release"},
					{Title: "Fallback ID"},
				},
			},
		},
	}

	msg, extraNodes, err := buildNativeFlowListMessage(&req, resolveListBody(&req), "original")
	if err != nil {
		t.Fatalf("buildNativeFlowListMessage returned error: %v", err)
	}

	if msg.DocumentWithCaptionMessage != nil {
		t.Fatalf("expected no legacy DocumentWithCaptionMessage wrapper")
	}
	if msg.ListMessage != nil {
		t.Fatalf("expected no legacy ListMessage")
	}
	im := msg.GetInteractiveMessage()
	if im == nil {
		t.Fatalf("expected InteractiveMessage")
	}
	if got := im.GetHeader().GetTitle(); got != "Campaigns" {
		t.Fatalf("header title = %q, want %q", got, "Campaigns")
	}
	if got := im.GetBody().GetText(); got != "Pick a template" {
		t.Fatalf("body = %q, want %q", got, "Pick a template")
	}
	if got := im.GetFooter().GetText(); got != "Powered by Wazzapi" {
		t.Fatalf("footer = %q, want %q", got, "Powered by Wazzapi")
	}

	nf := im.GetNativeFlowMessage()
	if nf == nil || len(nf.Buttons) != 1 {
		t.Fatalf("expected 1 native flow button, got %#v", nf)
	}
	btn := nf.Buttons[0]
	if got := btn.GetName(); got != "single_select" {
		t.Fatalf("button name = %q, want %q", got, "single_select")
	}

	var params singleSelectParams
	if err := json.Unmarshal([]byte(btn.GetButtonParamsJSON()), &params); err != nil {
		t.Fatalf("invalid button params JSON: %v", err)
	}
	if params.Title != "Open options" {
		t.Fatalf("params.Title = %q, want %q", params.Title, "Open options")
	}
	if len(params.Sections) != 1 || len(params.Sections[0].Rows) != 3 {
		t.Fatalf("unexpected sections: %#v", params.Sections)
	}
	rows := params.Sections[0].Rows
	if rows[0].ID != "promo_flash" || rows[0].Title != "Flash Sale" || rows[0].Description != "Short promo" {
		t.Fatalf("unexpected row[0]: %#v", rows[0])
	}
	if rows[1].ID != "promo_launch" || rows[1].Title != "Launch" || rows[1].Description != "Product release" {
		t.Fatalf("unexpected row[1]: %#v", rows[1])
	}
	if rows[2].ID != "Fallback ID" || rows[2].Description != "" {
		t.Fatalf("unexpected row[2]: %#v", rows[2])
	}

	if len(extraNodes) != 1 || extraNodes[0].Tag != "biz" {
		t.Fatalf("expected biz node, got %#v", extraNodes)
	}
	children, ok := extraNodes[0].Content.([]waBinary.Node)
	if !ok || len(children) != 1 || children[0].Tag != "interactive" {
		t.Fatalf("expected biz > interactive node, got %#v", extraNodes[0].Content)
	}
	if children[0].Attrs["type"] != "native_flow" || children[0].Attrs["v"] != "1" {
		t.Fatalf("unexpected interactive attrs: %#v", children[0].Attrs)
	}
	nfNodes, ok := children[0].Content.([]waBinary.Node)
	if !ok || len(nfNodes) != 1 || nfNodes[0].Tag != "native_flow" || nfNodes[0].Attrs["name"] != "mixed" {
		t.Fatalf("unexpected native_flow node: %#v", children[0].Content)
	}
}

func TestBuildNativeFlowListMessageLegacyFlatListAndDefaults(t *testing.T) {
	req := listSendInput{
		Phone:  "6287865022330",
		Body:   "Choose one",
		Footer: "Footer fallback",
		Title:  "Header fallback",
		List: []listItemInput{
			{Title: "First", Rowid: "r1"},
		},
	}

	msg, _, err := buildNativeFlowListMessage(&req, resolveListBody(&req), "original")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	im := msg.GetInteractiveMessage()
	if got := im.GetHeader().GetTitle(); got != "Header fallback" {
		t.Fatalf("header = %q, want %q", got, "Header fallback")
	}
	if got := im.GetFooter().GetText(); got != "Footer fallback" {
		t.Fatalf("footer = %q, want %q", got, "Footer fallback")
	}

	var params singleSelectParams
	if err := json.Unmarshal([]byte(im.GetNativeFlowMessage().Buttons[0].GetButtonParamsJSON()), &params); err != nil {
		t.Fatalf("unmarshal params: %v", err)
	}
	if params.Title != "Select" {
		t.Fatalf("default button text = %q, want %q", params.Title, "Select")
	}
	if len(params.Sections) != 1 || params.Sections[0].Title != "Header fallback" || params.Sections[0].Rows[0].ID != "r1" {
		t.Fatalf("unexpected legacy flat sections: %#v", params.Sections)
	}
}

func TestBuildNativeFlowListMessageRejectsEmptyRows(t *testing.T) {
	req := listSendInput{
		Phone:    "6287865022330",
		Desc:     "Empty list",
		Sections: []listSectionInput{{Title: "Empty", Rows: []listItemInput{{Title: "   "}}}},
	}
	if _, _, err := buildNativeFlowListMessage(&req, "Empty list", "original"); err == nil {
		t.Fatalf("expected error for empty rows")
	}
}
