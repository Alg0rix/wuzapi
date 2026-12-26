package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

const (
	listFormatEnvVar          = "WUZAPI_LIST_FORMAT"
	listFormatLegacy          = "legacy"
	listFormatLegacyBot       = "legacy_bot"
	listFormatDocumentCaption = "document_caption"
	listFormatNativeFlow      = "native_flow"
)

type listItemInput struct {
	Title          string `json:"title"`
	Description    string `json:"desc"`
	DescriptionAlt string `json:"description"`
	// ID fallback chain: id → RowId → RowID → rowId → rowID → title
	ID     string `json:"id"`
	RowId  string `json:"RowId"`
	RowID  string `json:"RowID"`
	Rowid  string `json:"rowId"`
	Rowid2 string `json:"rowID"`
}

type listSectionInput struct {
	Title string          `json:"title"`
	Rows  []listItemInput `json:"rows"`
}

type listSendInput struct {
	Format     string             `json:"Format,omitempty"`
	Envelope   string             `json:"Envelope,omitempty"`
	Phone      string             `json:"Phone"`
	ButtonText string             `json:"ButtonText"` // Label on the "open list" button (default: "Select")
	Desc       string             `json:"Desc"`       // Main body text. Fallback: Body, body, text
	Body       string             `json:"Body"`
	Body2      string             `json:"body"`
	Text       string             `json:"text"`
	TopText    string             `json:"TopText"` // Optional header title. Fallback: Title
	Title      string             `json:"Title"`
	FooterText string             `json:"FooterText"` // Optional footer. Fallback: Footer
	Footer     string             `json:"Footer"`
	Sections   []listSectionInput `json:"Sections"` // Preferred: multi-section
	List       []listItemInput    `json:"List"`     // Legacy: flat list (wrapped in single section)
	Id         string             `json:"Id"`       // Optional custom message ID

	ContextInfo   waE2E.ContextInfo `json:"ContextInfo"`
	QuotedMessage *waE2E.Message    `json:"QuotedMessage,omitempty"`
}

type singleSelectRow struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
}

type singleSelectSection struct {
	Title string            `json:"title,omitempty"`
	Rows  []singleSelectRow `json:"rows"`
}

type singleSelectParams struct {
	Title    string                `json:"title"`
	Sections []singleSelectSection `json:"sections"`
}

// resolveListFormat picks the wire format for SendList.
// Precedence: per-request Format → explicit non-original Envelope (native_flow)
// → WUZAPI_LIST_FORMAT env var → default "legacy".
func resolveListFormat(reqFormat, rawEnvelope string) (string, error) {
	candidate := strings.ToLower(strings.TrimSpace(reqFormat))
	if candidate == "" {
		envMode := strings.ToLower(strings.TrimSpace(rawEnvelope))
		if envMode == "fork" || envMode == "viewonce" {
			return listFormatNativeFlow, nil
		}
		candidate = strings.ToLower(strings.TrimSpace(os.Getenv(listFormatEnvVar)))
	}
	if candidate == "" {
		return listFormatLegacy, nil
	}
	switch candidate {
	case listFormatLegacy, listFormatLegacyBot, listFormatDocumentCaption, listFormatNativeFlow:
		return candidate, nil
	default:
		return "", fmt.Errorf("Format must be %s, %s, %s or %s", listFormatLegacy, listFormatLegacyBot, listFormatDocumentCaption, listFormatNativeFlow)
	}
}

func resolveListBody(req *listSendInput) string {
	for _, candidate := range []string{req.Desc, req.Body, req.Body2, req.Text} {
		if trimmed := strings.TrimSpace(candidate); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func resolveListHeader(req *listSendInput) string {
	for _, candidate := range []string{req.TopText, req.Title} {
		if trimmed := strings.TrimSpace(candidate); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func resolveListFooter(req *listSendInput) string {
	for _, candidate := range []string{req.FooterText, req.Footer} {
		if trimmed := strings.TrimSpace(candidate); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func resolveListRowID(item listItemInput) string {
	for _, v := range []string{item.ID, item.RowId, item.RowID, item.Rowid, item.Rowid2} {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return strings.TrimSpace(item.Title)
}

func resolveListRowDescription(item listItemInput) string {
	for _, v := range []string{item.Description, item.DescriptionAlt} {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func buildListContextInfo(req *listSendInput) *waE2E.ContextInfo {
	var ctxInfo waE2E.ContextInfo
	hasFields := false
	if req.ContextInfo.StanzaID != nil {
		qm := req.QuotedMessage
		if qm == nil {
			qm = &waE2E.Message{Conversation: proto.String("")}
		}
		ctxInfo.StanzaID = proto.String(*req.ContextInfo.StanzaID)
		ctxInfo.QuotedMessage = qm
		if req.ContextInfo.Participant != nil {
			ctxInfo.Participant = proto.String(*req.ContextInfo.Participant)
		}
		hasFields = true
	}
	if len(req.ContextInfo.MentionedJID) > 0 {
		ctxInfo.MentionedJID = req.ContextInfo.MentionedJID
		hasFields = true
	}
	if req.ContextInfo.IsForwarded != nil && *req.ContextInfo.IsForwarded {
		ctxInfo.IsForwarded = proto.Bool(true)
		hasFields = true
	}
	if !hasFields {
		return nil
	}
	return &ctxInfo
}

func buildSingleSelectSections(req *listSendInput) []singleSelectSection {
	var sections []singleSelectSection
	if len(req.Sections) > 0 {
		for _, sec := range req.Sections {
			rows := buildSingleSelectRows(sec.Rows)
			if len(rows) == 0 {
				continue
			}
			sections = append(sections, singleSelectSection{
				Title: strings.TrimSpace(sec.Title),
				Rows:  rows,
			})
		}
		return sections
	}

	rows := buildSingleSelectRows(req.List)
	if len(rows) == 0 {
		return nil
	}
	sectionTitle := resolveListHeader(req)
	if sectionTitle == "" {
		sectionTitle = "Menu"
	}
	return []singleSelectSection{{
		Title: sectionTitle,
		Rows:  rows,
	}}
}

func buildSingleSelectRows(items []listItemInput) []singleSelectRow {
	rows := make([]singleSelectRow, 0, len(items))
	for _, item := range items {
		rowTitle := strings.TrimSpace(item.Title)
		if rowTitle == "" {
			continue
		}
		rowID := resolveListRowID(item)
		if rowID == "" {
			rowID = rowTitle
		}
		rows = append(rows, singleSelectRow{
			ID:          rowID,
			Title:       rowTitle,
			Description: resolveListRowDescription(item),
		})
	}
	return rows
}

func buildListMessage(req *listSendInput, body, format, envelope string, isGroup bool) (*waE2E.Message, []waBinary.Node, error) {
	if format == listFormatNativeFlow {
		return buildNativeFlowListMessage(req, body, envelope)
	}
	return buildLegacyListMessage(req, body, format, isGroup)
}

// buildLegacyListMessage constructs a native waE2E.ListMessage (SINGLE_SELECT).
// Unlike pre-1.1.2 code, it does NOT attach a manual <biz><list .../></biz>
// node: whatsmeow >= 64f1e9c unwraps both plain ListMessage and
// DocumentWithCaptionMessage > ListMessage in getButtonTypeFromMessage and
// automatically appends one <biz><list v="2" type="single_select"/></biz> node.
// Adding a second <biz> node causes WhatsApp to reject the stanza with 479.
func buildLegacyListMessage(req *listSendInput, body, format string, isGroup bool) (*waE2E.Message, []waBinary.Node, error) {
	sections := buildSingleSelectSections(req)
	if len(sections) == 0 {
		return nil, nil, errors.New("no valid sections/rows found in Payload")
	}

	protoSections := make([]*waE2E.ListMessage_Section, 0, len(sections))
	for _, sec := range sections {
		protoRows := make([]*waE2E.ListMessage_Row, 0, len(sec.Rows))
		for _, r := range sec.Rows {
			row := &waE2E.ListMessage_Row{
				RowID: proto.String(r.ID),
				Title: proto.String(r.Title),
			}
			if r.Description != "" {
				row.Description = proto.String(r.Description)
			}
			protoRows = append(protoRows, row)
		}
		protoSec := &waE2E.ListMessage_Section{Rows: protoRows}
		if sec.Title != "" {
			protoSec.Title = proto.String(sec.Title)
		}
		protoSections = append(protoSections, protoSec)
	}

	buttonText := strings.TrimSpace(req.ButtonText)
	if buttonText == "" {
		buttonText = "Select"
	}

	listMsg := &waE2E.ListMessage{
		Description: proto.String(body),
		ButtonText:  proto.String(buttonText),
		ListType:    waE2E.ListMessage_SINGLE_SELECT.Enum(),
		Sections:    protoSections,
		ContextInfo: buildListContextInfo(req),
	}
	if topText := resolveListHeader(req); topText != "" {
		listMsg.Title = proto.String(topText)
	}
	if footerText := resolveListFooter(req); footerText != "" {
		listMsg.FooterText = proto.String(footerText)
	}

	switch format {
	case listFormatLegacy:
		return &waE2E.Message{ListMessage: listMsg}, nil, nil
	case listFormatLegacyBot, listFormatDocumentCaption:
		secret := make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return nil, nil, err
		}
		var finalMsg *waE2E.Message
		if format == listFormatDocumentCaption {
			finalMsg = &waE2E.Message{
				DocumentWithCaptionMessage: &waE2E.FutureProofMessage{
					Message: &waE2E.Message{ListMessage: listMsg},
				},
				MessageContextInfo: &waE2E.MessageContextInfo{MessageSecret: secret},
			}
		} else {
			finalMsg = &waE2E.Message{
				ListMessage:        listMsg,
				MessageContextInfo: &waE2E.MessageContextInfo{MessageSecret: secret},
			}
		}
		var extraNodes []waBinary.Node
		if !isGroup {
			extraNodes = []waBinary.Node{{
				Tag:   "bot",
				Attrs: waBinary.Attrs{"biz_bot": "1"},
			}}
		}
		return finalMsg, extraNodes, nil
	default:
		return nil, nil, fmt.Errorf("unsupported list format %q", format)
	}
}

// buildNativeFlowListMessage constructs a modern InteractiveMessage with a
// single_select native-flow button and the biz > interactive > native_flow
// stanza node. Kept behind Format="native_flow" for comparison/fallback.
func buildNativeFlowListMessage(req *listSendInput, body, envelope string) (*waE2E.Message, []waBinary.Node, error) {
	sections := buildSingleSelectSections(req)
	if len(sections) == 0 {
		return nil, nil, errors.New("no valid sections/rows found in Payload")
	}

	buttonText := strings.TrimSpace(req.ButtonText)
	if buttonText == "" {
		buttonText = "Select"
	}

	paramsJSON, err := json.Marshal(singleSelectParams{
		Title:    buttonText,
		Sections: sections,
	})
	if err != nil {
		return nil, nil, err
	}

	ctxInfo := buildListContextInfo(req)
	if ctxInfo == nil {
		ctxInfo = &waE2E.ContextInfo{}
	}

	topText := resolveListHeader(req)
	footerText := resolveListFooter(req)

	interactiveMsg := &waE2E.InteractiveMessage{
		Header:      &waE2E.InteractiveMessage_Header{},
		Body:        &waE2E.InteractiveMessage_Body{Text: proto.String(body)},
		ContextInfo: ctxInfo,
		InteractiveMessage: &waE2E.InteractiveMessage_NativeFlowMessage_{
			NativeFlowMessage: &waE2E.InteractiveMessage_NativeFlowMessage{
				Buttons: []*waE2E.InteractiveMessage_NativeFlowMessage_NativeFlowButton{{
					Name:             proto.String("single_select"),
					ButtonParamsJSON: proto.String(string(paramsJSON)),
				}},
				MessageVersion: proto.Int32(1),
			},
		},
	}
	if topText != "" {
		interactiveMsg.Header.Title = proto.String(topText)
	}
	if footerText != "" {
		interactiveMsg.Footer = &waE2E.InteractiveMessage_Footer{Text: proto.String(footerText)}
	}

	finalMsg := &waE2E.Message{InteractiveMessage: interactiveMsg}
	extraNodes := []waBinary.Node{{
		Tag: "biz",
		Content: []waBinary.Node{{
			Tag:   "interactive",
			Attrs: waBinary.Attrs{"type": "native_flow", "v": "1"},
			Content: []waBinary.Node{{
				Tag:   "native_flow",
				Attrs: waBinary.Attrs{"v": "9", "name": "mixed"},
			}},
		}},
	}}

	if envelope != "original" {
		return buildButtonEnvelope(interactiveMsg, envelope, topText)
	}
	return finalMsg, extraNodes, nil
}
