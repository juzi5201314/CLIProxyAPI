package modeldetection

import (
	"bytes"
	"strings"

	"github.com/MoeForge/moego/ojson"
)

type streamStatus struct {
	completed bool
	finish    string
	error     string
}

func consumeStreamChunk(pending *[]byte, chunk []byte, protocol string, answer *strings.Builder, responseModel, responseID *string, status *streamStatus) {
	// CPA can deliver individual SSE lines without trailing newlines.
	trimmed := bytes.TrimLeft(chunk, " \t")
	if len(*pending) > 0 && !bytes.HasSuffix(*pending, []byte("\n")) && !bytes.HasSuffix(*pending, []byte("\r")) &&
		(bytes.HasPrefix(trimmed, []byte("data:")) || bytes.HasPrefix(trimmed, []byte("event:")) || bytes.HasPrefix(trimmed, []byte(":"))) {
		*pending = append(*pending, '\n')
	}
	*pending = append(*pending, chunk...)
	consumeStreamFrames(pending, protocol, answer, responseModel, responseID, status)
	if consumeStreamFrame(*pending, protocol, answer, responseModel, responseID, status) {
		*pending = (*pending)[:0]
	}
}

func responseText(protocol string, body []byte) (string, string, string) {
	var text strings.Builder
	switch protocol {
	case "responses":
		result := ojson.GetBytesNoCopy(body, "output_text")
		appendText(&text, result)
		if text.Len() == 0 {
			for _, item := range ojson.GetBytesNoCopy(body, "output").Array() {
				appendText(&text, item.Get("content"))
			}
		}
	case "chat_completions":
		appendText(&text, ojson.GetBytesNoCopy(body, "choices.0.message.content"))
	case "messages":
		appendText(&text, ojson.GetBytesNoCopy(body, "content"))
	case "gemini":
		for _, candidate := range ojson.GetBytesNoCopy(body, "candidates").Array() {
			appendGeminiText(&text, candidate.Get("content.parts"))
		}
	}
	return text.String(), firstString(body, "model", "modelVersion"), firstString(body, "id", "responseId")
}

func responseCompletionError(protocol string, body []byte) string {
	var finish string
	switch protocol {
	case "responses":
		finish = ojson.GetBytesNoCopy(body, "status").String()
		if finish == "" {
			finish = "missing finish status"
		}
	case "chat_completions":
		if firstString(body, "choices.0.message.refusal") != "" {
			return "refusal"
		}
		finish = ojson.GetBytesNoCopy(body, "choices.0.finish_reason").String()
	case "messages":
		finish = ojson.GetBytesNoCopy(body, "stop_reason").String()
	case "gemini":
		candidates := ojson.GetBytesNoCopy(body, "candidates").Array()
		if len(candidates) == 0 {
			return "missing finish status"
		}
		finish = ojson.GetBytesNoCopy(body, "candidates.0.finishReason").String()
		if finish == "STOP" {
			finish = "stop"
		}
	}
	return finishError(finish)
}

func finishError(finish string) string {
	switch finish {
	case "stop", "end_turn", "completed":
		return ""
	case "":
		return "missing finish status"
	default:
		return finish
	}
}

func appendText(builder *strings.Builder, value ojson.Result) {
	if !value.Exists() {
		return
	}
	if value.IsArray() {
		for _, item := range value.Array() {
			if item.Get("text").Exists() {
				builder.WriteString(item.Get("text").String())
			}
		}
		return
	}
	builder.WriteString(value.String())
}

func appendGeminiText(builder *strings.Builder, parts ojson.Result) {
	for _, part := range parts.Array() {
		if !part.Get("thought").Bool() {
			appendText(builder, part.Get("text"))
		}
	}
}

func firstString(body []byte, paths ...string) string {
	for _, path := range paths {
		value := ojson.GetBytesNoCopy(body, path)
		if value.Exists() && value.String() != "" {
			return value.String()
		}
	}
	return ""
}

func consumeStreamFrames(pending *[]byte, protocol string, answer *strings.Builder, responseModel, responseID *string, status *streamStatus) {
	for {
		index := bytes.Index(*pending, []byte("\n\n"))
		separatorLength := 2
		if crlfIndex := bytes.Index(*pending, []byte("\r\n\r\n")); crlfIndex >= 0 && (index < 0 || crlfIndex < index) {
			index = crlfIndex
			separatorLength = 4
		}
		if index < 0 {
			return
		}
		consumeStreamFrame((*pending)[:index], protocol, answer, responseModel, responseID, status)
		*pending = (*pending)[index+separatorLength:]
	}
}

func consumeStreamFrame(frame []byte, protocol string, answer *strings.Builder, responseModel, responseID *string, status *streamStatus) bool {
	frame = bytes.TrimSpace(frame)
	if len(frame) == 0 {
		return true
	}
	body := frame
	var event string
	if frame[0] != '{' && frame[0] != '[' {
		var dataLines [][]byte
		for line := range bytes.SplitSeq(frame, []byte("\n")) {
			line = bytes.TrimSpace(line)
			if value, ok := bytes.CutPrefix(line, []byte("data:")); ok {
				dataLines = append(dataLines, bytes.TrimSpace(value))
			} else if value, ok := bytes.CutPrefix(line, []byte("event:")); ok {
				event = string(bytes.TrimSpace(value))
			}
		}
		if len(dataLines) == 0 {
			return false
		}
		body = bytes.Join(dataLines, []byte("\n"))
	}
	if bytes.Equal(body, []byte("[DONE]")) {
		status.completed = status.error == "" && finishError(status.finish) == ""
		if !status.completed && status.error == "" {
			status.error = finishError(status.finish)
		}
		return true
	}
	if !ojson.ValidBytes(body) {
		return false
	}
	if kind := firstString(body, "type"); kind != "" {
		event = kind
	}
	if *responseModel == "" {
		*responseModel = firstString(body, "model", "response.model", "message.model", "modelVersion")
	}
	if *responseID == "" {
		*responseID = firstString(body, "id", "response.id", "message.id", "responseId")
	}
	updateStreamStatus(protocol, event, body, status)
	switch protocol {
	case "responses":
		if event == "response.output_text.delta" {
			answer.WriteString(ojson.GetBytesNoCopy(body, "delta").String())
		} else if answer.Len() == 0 && event == "response.output_text.done" {
			answer.WriteString(ojson.GetBytesNoCopy(body, "text").String())
		} else if answer.Len() == 0 && event == "response.output_item.done" {
			appendText(answer, ojson.GetBytesNoCopy(body, "item.content"))
		} else if answer.Len() == 0 && event == "response.completed" {
			text, _, _ := responseText(protocol, []byte(ojson.GetBytesNoCopy(body, "response").Raw))
			answer.WriteString(text)
		}
	case "chat_completions":
		appendText(answer, ojson.GetBytesNoCopy(body, "choices.0.delta.content"))
	case "messages":
		if event == "content_block_start" {
			appendText(answer, ojson.GetBytesNoCopy(body, "content_block.text"))
		} else {
			appendText(answer, ojson.GetBytesNoCopy(body, "delta.text"))
		}
	case "gemini":
		for _, candidate := range ojson.GetBytesNoCopy(body, "candidates").Array() {
			appendGeminiText(answer, candidate.Get("content.parts"))
		}
	}
	return true
}

func updateStreamStatus(protocol, event string, body []byte, status *streamStatus) {
	switch protocol {
	case "responses":
		switch event {
		case "response.completed":
			status.finish = ojson.GetBytesNoCopy(body, "response.status").String()
			if status.finish == "" {
				status.finish = "completed"
			}
			if status.error == "" {
				status.error = finishError(status.finish)
			}
			status.completed = status.error == ""
		case "response.refusal.delta":
			status.error = "refusal"
		case "response.failed", "response.incomplete":
			reason := firstString(body, "response.error.message", "response.incomplete_details.reason")
			if reason == "" {
				reason = event
			}
			status.error = "Responses request did not complete: " + reason
		}
	case "chat_completions":
		if firstString(body, "choices.0.delta.refusal") != "" {
			status.error = "refusal"
		}
		if finish := firstString(body, "choices.0.finish_reason"); finish != "" {
			status.finish = finish
			if status.error == "" {
				status.error = finishError(finish)
			}
			status.completed = status.error == ""
		}
	case "messages":
		if finish := ojson.GetBytesNoCopy(body, "delta.stop_reason").String(); finish != "" {
			status.finish = finish
		}
		if event == "message_stop" {
			if status.error == "" {
				status.error = finishError(status.finish)
			}
			status.completed = status.error == ""
		}
	case "gemini":
		finish := ojson.GetBytesNoCopy(body, "candidates.0.finishReason").String()
		if finish == "STOP" {
			finish = "stop"
		}
		if finish != "" {
			status.finish = finish
			if status.error == "" {
				status.error = finishError(finish)
			}
			status.completed = status.error == ""
		}
	}
}
