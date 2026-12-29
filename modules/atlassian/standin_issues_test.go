package main

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"
)

// file is one that is attached somewhere.
type file struct {
	name, kind, on string
	content        []byte
	size           int64 // said in place of the content's own
}

func (f file) length() int64 { return max(f.size, int64(len(f.content))) }

func (f file) asPageFile(id string) row {
	return row{"id": id, "title": f.name, "mediaType": f.kind, "fileSize": f.length(), "createdAt": "2026-12-28T09:00:00Z", "pageId": f.on, "webuiLink": "/pages/viewpageattachments.action?pageId=" + f.on}
}

// issuesAt is what the stand-in has of issues: one, ENG-7, and what a new one takes.
type issuesAt struct {
	takes    map[string]row // the fields of an issue, by their ids
	onTheWay map[string]row // those of its one transition
	has      row            // the fields of ENG-7
	names    map[string]string
	kinds    map[string]row
	links    []row
	comments map[string]row
}

func aDesk() issuesAt {
	choice := func(id, value string) row { return row{"id": id, "value": value} }
	severity := row{"name": "Severity", "required": true, "schema": row{"type": "option", "custom": "com.example:select"}, "allowedValues": []row{choice("1", "High"), choice("2", "Low")}}
	return issuesAt{
		takes: map[string]row{
			"summary":           {"name": "Summary", "required": true, "schema": row{"type": "string"}},
			"reporter":          {"name": "Reporter", "required": true, "schema": row{"type": "user"}},
			"project":           {"name": "Project", "required": true, "schema": row{"type": "project"}},
			"issuetype":         {"name": "Issue Type", "required": true, "schema": row{"type": "issuetype"}},
			"components":        {"name": "Components", "schema": row{"type": "array", "items": "component"}, "allowedValues": []row{{"id": "31", "name": "API"}, {"id": "32", "name": "Web, old"}}},
			"customfield_10016": {"name": "Story Points", "schema": row{"type": "number", "custom": "com.example:float"}},
			"customfield_10020": {"name": "Sprint", "schema": row{"type": "array", "items": "json", "custom": "com.pyxis.greenhopper.jira:gh-sprint"}},
			"customfield_10030": severity,
			"customfield_10031": {"name": "Area", "schema": row{"type": "option-with-child"}, "allowedValues": []row{{"id": "5", "value": "Shop", "children": []row{choice("51", "Cart")}}}},
			"customfield_10032": {"name": "Team", "schema": row{"type": "string"}},
			"customfield_10033": {"name": "Team", "schema": row{"type": "user"}},
			"customfield_10034": {"name": "Impact", "required": true, "hasDefaultValue": true, "schema": row{"type": "any"}},
		},
		onTheWay: map[string]row{"resolution": {"name": "Resolution", "required": true, "schema": row{"type": "resolution"}, "allowedValues": []row{{"id": "9", "name": "Done"}}}},
		names:    map[string]string{}, kinds: map[string]row{}, comments: map[string]row{},
	}
}

// refuse says which required fields are not among those that were sent, as Jira does: by the
// id alone.
func (d issuesAt) refuse(w http.ResponseWriter, takes map[string]row, sent map[string]any) bool {
	lacks := map[string]string{}
	for id, f := range takes {
		if f["required"] == true && f["hasDefaultValue"] != true && sent[id] == nil && id != "reporter" {
			lacks[id] = "It is required."
		}
	}
	if len(lacks) > 0 {
		w.WriteHeader(http.StatusBadRequest)
		say(w, row{"errorMessages": []string{}, "errors": lacks})
	}
	return len(lacks) > 0
}

func (a *atlassian) issue(w http.ResponseWriter, r *http.Request, path []string, body []byte, no func(int, string)) {
	d := &a.desk
	var sent struct {
		Fields map[string]any
		Type, InwardIssue, OutwardIssue,
		Transition row
	}
	_ = json.Unmarshal(body, &sent)
	switch at := r.Method + " " + strings.Join(path, "/"); {
	case at == "POST issue":
		if !d.refuse(w, d.takes, sent.Fields) {
			say(w, row{"id": "1", "key": "ENG-7"})
		}
	case at == "GET issue/createmeta/ENG/issuetypes":
		say(w, row{"startAt": 0, "total": 2, "issueTypes": []row{{"id": "3", "name": "Bug"}, {"id": "4", "name": "Task"}}})
	case at == "GET issue/createmeta/ENG/issuetypes/4": // two pages
		ids := []string{}
		for id := range d.takes {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		from, rows := 0, []row{}
		if r.URL.Query().Get("startAt") != "0" {
			from = 5
		}
		for _, id := range ids[from:] {
			f := row{"fieldId": id}
			for k, v := range d.takes[id] {
				f[k] = v
			}
			rows = append(rows, f)
		}
		say(w, row{"startAt": from, "total": len(ids), "fields": rows[:min(len(rows), 5+from*2)]})
	case at == "GET issue/ENG-7/editmeta":
		say(w, row{"fields": d.takes})
	case at == "GET issue/ENG-7/transitions":
		say(w, row{"transitions": []row{{"id": "41", "name": "Close", "fields": d.onTheWay}}})
	case at == "POST issue/ENG-7/transitions":
		if !d.refuse(w, d.onTheWay, sent.Fields) {
			w.WriteHeader(http.StatusNoContent)
		}
	case at == "GET issueLinkType":
		say(w, row{"issueLinkTypes": []row{{"id": "70", "name": "Blocks", "inward": "is blocked by", "outward": "blocks"}, {"id": "71", "name": "Relates", "inward": "relates to", "outward": "relates to"}}})
	case at == "POST issueLink":
		d.links = append(d.links, row{"type": sent.Type["id"], "in": sent.InwardIssue["key"], "out": sent.OutwardIssue["key"]})
		w.WriteHeader(http.StatusCreated)
	case at == "GET issue/ENG-7":
		a.search = append(a.search, r.URL.RawQuery)
		fields := row{}
		for k, v := range d.has {
			fields[k] = v
		}
		links := []row{}
		for _, l := range d.links { // the inward end is the one that blocks
			about := row{"type": row{"id": l["type"], "inward": "is blocked by", "outward": "blocks"}}
			end := func(key any) row {
				return row{"key": key, "fields": row{"summary": "The other", "status": row{"name": "Open"}}}
			}
			if l["in"] == "ENG-7" {
				about["outwardIssue"] = end(l["out"])
			} else {
				about["inwardIssue"] = end(l["in"])
			}
			links = append(links, about)
		}
		fields["issuelinks"] = links
		say(w, row{"key": "ENG-7", "names": d.names, "schema": d.kinds, "fields": fields})
	case len(path) == 3 && path[2] == "watchers":
		rows := []row{}
		for _, id := range a.watchers[path[1]] {
			rows = append(rows, row{"accountId": id, "displayName": "Somebody"})
		}
		say(w, row{"watchCount": len(rows), "watchers": rows})
	case at == "POST issue/ENG-7/comment":
		say(w, row{"id": "c-1"})
	case len(path) == 4 && path[2] == "comment" && r.Method == http.MethodGet:
		if d.comments[path[3]] == nil {
			no(http.StatusNotFound, "Can not find a comment for the id")
			return
		}
		say(w, d.comments[path[3]])
	case at == "POST issue/ENG-7/attachments":
		a.attached(w, r, body, "ENG-7", no, func(id string) any { return []row{{"id": id}} })
	case path[0] == "attachment" && path[1] == "content":
		a.download(w, path[2], no)
	case path[0] == "attachment":
		f := a.kept[path[1]]
		if f == nil {
			no(http.StatusNotFound, "The attachment with id '"+path[1]+"' does not exist")
			return
		}
		say(w, row{"id": path[1], "filename": f.name, "mimeType": f.kind, "size": f.length()})
	case r.Method == http.MethodGet:
		no(http.StatusNotFound, "Issue does not exist or you do not have permission to see it.")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// attached keeps the file of a form. Atlassian takes one only with a header that no form of a
// browser's can have.
func (a *atlassian) attached(w http.ResponseWriter, r *http.Request, body []byte, on string, no func(int, string), answer func(id string) any) {
	kind, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "multipart/form-data" || r.Header.Get("X-Atlassian-Token") != "no-check" {
		no(http.StatusForbidden, "XSRF check failed")
		return
	}
	part, err := multipart.NewReader(strings.NewReader(string(body)), params["boundary"]).NextPart()
	if err != nil || part.FormName() != "file" {
		no(http.StatusBadRequest, fmt.Sprint("no file: ", err))
		return
	}
	content, _ := io.ReadAll(part)
	id := "att" + a.next()
	a.kept[id] = &file{name: part.FileName(), kind: part.Header.Get("Content-Type"), on: on, content: content}
	say(w, answer(id))
}

func (a *atlassian) download(w http.ResponseWriter, id string, no func(int, string)) {
	f := a.kept[id]
	if f == nil {
		no(http.StatusNotFound, "no such file")
		return
	}
	w.Header().Set("Content-Type", f.kind)
	_, _ = w.Write(f.content)
}

// below is what stands under a page at version 1 of Confluence's API.
func (a *atlassian) below(w http.ResponseWriter, r *http.Request, path []string, body []byte, no func(int, string)) {
	p := a.pages["pages/"+path[0]]
	switch {
	case p == nil:
		no(http.StatusNotFound, "no such page")
	case path[1] == "move" && path[2] == "append" && a.pages["pages/"+path[3]] != nil:
		p["parentId"] = path[3]
		say(w, row{"pageId": path[0]})
	case r.Method == http.MethodPut && path[1] == "child":
		a.attached(w, r, body, path[0], no, func(id string) any { return row{"results": []row{{"id": id}}} })
	case path[1] == "child" && len(path) == 5 && path[4] == "download":
		a.download(w, path[3], no)
	default:
		no(http.StatusNotFound, "no such page")
	}
}
