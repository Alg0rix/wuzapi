package main

import (
	"encoding/json"
	"testing"

	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestResolveListFormat(t *testing.T) {
	t.Setenv(listFormatEnvVar, "")

	cases := []struct {
		name     string
		envVal   string
		reqFmt   string
		envelope string
		want     string
		wantErr  bool
	}{
		{name: "default legacy", want: listFormatLegacy},
		{name: "env override document_caption", envVal: "document_caption", want: listFormatDocumentCaption},
		{name: "request overrides env", envVal: "native_flow", reqFmt: "legacy_bot", want: listFormatLegacyBot},
		{name: "explicit fork envelope selects native_flow", envelope: "fork", want: listFormatNativeFlow},
		{name: "explicit viewonce envelope selects native_flow", envelope: "viewonce", want: listFormatNativeFlow},
		{name: "original envelope keeps legacy default", envelope: "original", want: listFormatLegacy},
		{name: "invalid format rejected", reqFmt: "unknown", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(listFormatEnvVar, tc.envVal)
			got, err := resolveListFormat(tc.reqFmt, tc.envelope)
			if (err != nil) != tc.wantErr {
				t.Fatalf("resolveListFormat(%q, %q) err = %v, wantErr=%v", tc.reqFmt, tc.envelope, err, tc.wantErr)
			}
			if got != tc.want {
				t.Fatalf("resolveListFormat(%q, %q) = %q, want %q", tc.reqFmt, tc.envelope, got, tc.want)
			}
		})
	}
}

func TestBuildLegacyListMessageDefault(t *testing.T) {
	req := listSendInput{
		Phone:      "6285172209253",
		Desc:       "Choose an option",
		ButtonText: "Open menu",
		TopText:    "Support",
		FooterText: "WazzAPI",
		Sections: []listSectionInput{
			{
				Title: "Options",
				Rows: []listItemInput{
					{Title: "Billing", RowId: "opt_billing"},
					{Title: "Technical", ID: "opt_tech", DescriptionAlt: "API help"},
					{Title: "Fallback ID"},
				},
			},
		},
	}

	msg, extraNodes, err := buildListMessage(&req, resolveListBody(&req), listFormatLegacy, "original", false)
	if err != nil {
		t.Fatalf("buildListMessage returned error: %v", err)
	}
	if msg.ViewOnceMessage != nil || msg.ViewOnceMessageV2 != nil || msg.DocumentWithCaptionMessage != nil {
		t.Fatalf("expected plain ListMessage without wrapper, got %#v", msg)
	}
	if msg.InteractiveMessage != nil {
		t.Fatalf("expected no InteractiveMessage in legacy mode")
	}
	if msg.MessageContextInfo != nil {
		t.Fatalf("expected no MessageContextInfo in plain legacy mode")
	}
	if len(extraNodes) != 0 {
		t.Fatalf("expected no manual extraNodes in legacy mode (whatsmeow adds single <biz>), got %#v", extraNodes)
	}

	lm := msg.GetListMessage()
	if lm == nil {
		t.Fatalf("expected ListMessage")
	}
	if got := lm.GetTitle(); got != "Support" {
		t.Fatalf("title = %q, want %q", got, "Support")
	}
	if got := lm.GetDescription(); got != "Choose an option" {
		t.Fatalf("description = %q, want %q", got, "Choose an option")
	}
	if got := lm.GetButtonText(); got != "Open menu" {
		t.Fatalf("buttonText = %q, want %q", got, "Open menu")
	}
	if got := lm.GetFooterText(); got != "WazzAPI" {
		t.Fatalf("footerText = %q, want %q", got, "WazzAPI")
	}
	if got := lm.GetListType(); got != waE2E.ListMessage_SINGLE_SELECT {
		t.Fatalf("listType = %v, want SINGLE_SELECT", got)
	}
	if len(lm.Sections) != 1 || len(lm.Sections[0].Rows) != 3 {
		t.Fatalf("unexpected sections: %#v", lm.Sections)
	}
	if lm.Sections[0].Rows[0].GetRowID() != "opt_billing" || lm.Sections[0].Rows[0].Description != nil {
		t.Fatalf("row[0] = %#v, want id=opt_billing with nil description", lm.Sections[0].Rows[0])
	}
	if lm.Sections[0].Rows[1].GetRowID() != "opt_tech" || lm.Sections[0].Rows[1].GetDescription() != "API help" {
		t.Fatalf("row[1] = %#v", lm.Sections[0].Rows[1])
	}
	if lm.Sections[0].Rows[2].GetRowID() != "Fallback ID" {
		t.Fatalf("row[2] = %#v", lm.Sections[0].Rows[2])
	}
}

func TestBuildLegacyListMessageDocumentCaptionAndLegacyBot(t *testing.T) {
	req := listSendInput{
		Phone: "6285172209253",
		Desc:  "Pick one",
		Sections: []listSectionInput{{
			Title: "Choices",
			Rows:  []listItemInput{{Title: "One", ID: "one"}},
		}},
		ContextInfo: waE2E.ContextInfo{
			StanzaID: proto.String("QUOTED_1"),
		},
	}

	for _, format := range []string{listFormatLegacyBot, listFormatDocumentCaption} {
		t.Run(format+"_1to1", func(t *testing.T) {
			msg, extraNodes, err := buildListMessage(&req, resolveListBody(&req), format, "original", false)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := len(msg.GetMessageContextInfo().GetMessageSecret()); got != 32 {
				t.Fatalf("MessageSecret length = %d, want 32", got)
			}
			// Verify whatsmeow's UnwrapMessage finds ListMessage (so whatsmeow adds
			// the single <biz><list v="2" type="single_select"/></biz> node) and
			// that extraNodes contains ONLY <bot biz_bot="1"/>, never a duplicate <biz>.
			unwrapped := events.UnwrapMessage(msg)
			if unwrapped.GetListMessage() == nil {
				t.Fatalf("whatsmeow UnwrapMessage did not expose ListMessage for %s", format)
			}
			if (msg.GetDocumentWithCaptionMessage() != nil) != (format == listFormatDocumentCaption) {
				t.Fatalf("unexpected DocumentWithCaptionMessage presence for %s", format)
			}
			if unwrapped.GetListMessage().GetContextInfo().GetStanzaID() != "QUOTED_1" {
				t.Fatalf("expected quoted ContextInfo to be preserved")
			}
			if len(extraNodes) != 1 || extraNodes[0].Tag != "bot" || extraNodes[0].Attrs["biz_bot"] != "1" {
				t.Fatalf("expected single <bot biz_bot=1/> node without duplicate <biz>, got %#v", extraNodes)
			}
		})

		t.Run(format+"_group_omits_bot_node", func(t *testing.T) {
			_, extraNodes, err := buildListMessage(&req, resolveListBody(&req), format, "original", true)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(extraNodes) != 0 {
				t.Fatalf("expected no extraNodes for group chat, got %#v", extraNodes)
			}
		})
	}
}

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

func TestBuildListMessageRejectsEmptyRows(t *testing.T) {
	req := listSendInput{
		Phone:    "6287865022330",
		Desc:     "Empty list",
		Sections: []listSectionInput{{Title: "Empty", Rows: []listItemInput{{Title: "   "}}}},
	}
	for _, format := range []string{listFormatLegacy, listFormatLegacyBot, listFormatDocumentCaption, listFormatNativeFlow} {
		if _, _, err := buildListMessage(&req, "Empty list", format, "original", false); err == nil {
			t.Fatalf("expected error for empty rows in format %s", format)
		}
	}
}
