package main

import (
	"encoding/json"
	"errors"
	"strings"

	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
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

// buildNativeFlowListMessage constructs a modern InteractiveMessage with a
// single_select native-flow button and the biz > interactive > native_flow
// stanza node. WhatsApp rejects legacy ListMessage stanzas with error 479.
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

	var ctxInfo waE2E.ContextInfo
	if req.ContextInfo.StanzaID != nil {
		qm := req.QuotedMessage
		if qm == nil {
			qm = &waE2E.Message{Conversation: proto.String("")}
		}
		ctxInfo = waE2E.ContextInfo{
			StanzaID:      proto.String(*req.ContextInfo.StanzaID),
			QuotedMessage: qm,
		}
		if req.ContextInfo.Participant != nil {
			ctxInfo.Participant = proto.String(*req.ContextInfo.Participant)
		}
	}
	if req.ContextInfo.MentionedJID != nil {
		ctxInfo.MentionedJID = req.ContextInfo.MentionedJID
	}
	if req.ContextInfo.IsForwarded != nil && *req.ContextInfo.IsForwarded {
		ctxInfo.IsForwarded = proto.Bool(true)
	}

	topText := resolveListHeader(req)
	footerText := resolveListFooter(req)

	interactiveMsg := &waE2E.InteractiveMessage{
		Header:      &waE2E.InteractiveMessage_Header{},
		Body:        &waE2E.InteractiveMessage_Body{Text: proto.String(body)},
		ContextInfo: &ctxInfo,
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
