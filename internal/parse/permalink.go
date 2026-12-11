package parse

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

var reGroupPostPath = regexp.MustCompile(`^/groups/(\d+)/(?:posts|permalink)/(\d+)/?$`)

// GroupPostPermalink validates a real Facebook post URL and removes tracking.
// A commerce ID is not a post ID; never construct a post URL from that ID.
func GroupPostPermalink(raw, groupID string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Scheme != "https" ||
		(u.Host != "www.facebook.com" && u.Host != "facebook.com" && u.Host != "m.facebook.com") {
		return ""
	}
	m := reGroupPostPath.FindStringSubmatch(u.Path)
	if m == nil || (groupID != "" && m[1] != groupID) {
		return ""
	}
	return "https://www.facebook.com/groups/" + m[1] + "/posts/" + m[2] + "/"
}

// embeddedPermalinks associates a listing with its enclosing Story, or its own
// share_uri on a detail page. Only JSON script data is read, never post text.
// Pages also contain recommendations and notifications: a global URL search
// would silently attach somebody else's post to the listing.
func embeddedPermalinks(doc *html.Node) map[string]map[string]bool {
	links := map[string]map[string]bool{}
	add := func(id, link string) {
		if id == "" || link == "" {
			return
		}
		if links[id] == nil {
			links[id] = map[string]bool{}
		}
		links[id][link] = true
	}
	str := func(m map[string]any, key string) string { s, _ := m[key].(string); return s }
	ownLink := func(m map[string]any) string {
		for _, key := range []string{"share_uri", "permalink_url", "url"} {
			if link := GroupPostPermalink(str(m, key), ""); link != "" {
				return link
			}
		}
		return ""
	}
	var walkJSON func(any, string)
	walkJSON = func(v any, storyLink string) {
		switch v := v.(type) {
		case map[string]any:
			postID := str(v, "post_id")
			if str(v, "__typename") == "Story" || postID != "" {
				storyLink = ownLink(v) // reset at each story, including unrelated ones
				add(postID, storyLink)
			}
			if str(v, "__typename") == "GroupCommerceProductItem" || str(v, "__isMarketplaceListingRenderable") != "" {
				link := ownLink(v)
				if story, ok := v["story"].(map[string]any); link == "" && ok {
					link = ownLink(story)
				}
				if link == "" {
					link = storyLink
				}
				add(str(v, "id"), link)
			}
			for _, child := range v {
				walkJSON(child, storyLink)
			}
		case []any:
			for _, child := range v {
				walkJSON(child, storyLink)
			}
		}
	}
	var walkDOM func(*html.Node)
	walkDOM = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "script" && attr(n, "type") == "application/json" {
			var data strings.Builder
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.TextNode {
					data.WriteString(c.Data)
				}
			}
			dec := json.NewDecoder(strings.NewReader(data.String()))
			for {
				var v any
				if dec.Decode(&v) != nil {
					break
				}
				walkJSON(v, "")
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walkDOM(c)
		}
	}
	walkDOM(doc)
	return links
}

func choosePermalink(links map[string]bool, groupID string) string {
	chosen := ""
	for link := range links {
		if GroupPostPermalink(link, groupID) == "" {
			continue
		}
		if chosen != "" && chosen != link {
			return "" // ambiguous cross-posts: do not guess
		}
		chosen = link
	}
	return chosen
}
