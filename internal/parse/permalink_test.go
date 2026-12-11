package parse

import (
	"strings"
	"testing"
)

func TestGroupPostPermalink(t *testing.T) {
	for _, tc := range []struct{ raw, group, want string }{
		{"https://www.facebook.com/groups/123/permalink/456/?sale_post_id=456", "123", "https://www.facebook.com/groups/123/posts/456/"},
		{"https://m.facebook.com/groups/123/posts/456/", "123", "https://www.facebook.com/groups/123/posts/456/"},
		{"https://www.facebook.com/groups/999/posts/456/", "123", ""},
		{"https://www.facebook.com.evil.test/groups/123/posts/456/", "123", ""},
		{"https://evil.test/groups/123/posts/456/", "123", ""},
		{"https://www.facebook.com/commerce/listing/456/", "123", ""},
	} {
		if got := GroupPostPermalink(tc.raw, tc.group); got != tc.want {
			t.Errorf("GroupPostPermalink(%q, %q) = %q, want %q", tc.raw, tc.group, got, tc.want)
		}
	}
}

func TestFeedResolvesCommerceIDToDifferentPostID(t *testing.T) {
	// The visible timestamp has an obfuscated href. Its enclosing Story JSON
	// has the real post URL, and its attachment points to a different item ID.
	frag := article("777", "888", "", "2,000") + `<script type="application/json">{
	  "__typename":"Story", "post_id":"456",
	  "url":"https:\/\/www.facebook.com\/groups\/123\/permalink\/456\/?sale_post_id=456",
	  "attachments":[{"target":{"__typename":"GroupCommerceProductItem","id":"777"}}],
	  "recommendation":{"__typename":"Story","post_id":"999",
	     "url":"https://www.facebook.com/groups/123/posts/999/",
	     "attachments":[{"target":{"__typename":"GroupCommerceProductItem","id":"222"}}]}
	}</script>`
	got := ArticlesForGroup(mustParse(t, frag), "123")
	if len(got) != 1 || got[0].ID != "777" || got[0].Permalink != "https://www.facebook.com/groups/123/posts/456/" {
		t.Fatalf("must keep commerce identity but link to its own Story: %+v", got)
	}
	if got[0].Text != "" {
		t.Fatalf("empty body became UI text: %q", got[0].Text)
	}
	wrongGroup := ArticlesForGroup(mustParse(t, frag), "321")
	if strings.Contains(wrongGroup[0].Permalink, "/groups/123/") {
		t.Fatal("must not link to a different monitored group")
	}
}

func TestFeedPrefersPostLinkAfterCommerceAttachment(t *testing.T) {
	frag := article("777", "888", "內容", "2000")
	frag = strings.TrimSuffix(frag, "</div>") + `<a href="/groups/123/posts/456/?ref=share">時間</a></div>`
	got := parseHTML(t, frag)
	if len(got) != 1 || got[0].ID != "777" || got[0].Permalink != "https://www.facebook.com/groups/123/posts/456/" {
		t.Fatalf("commerce anchor must not win merely by appearing first: %+v", got)
	}
}

func TestEmptyDescriptionDoesNotBecomeFacebookLabels(t *testing.T) {
	for _, body := range []string{"", "<span> </span>"} {
		frag := strings.Replace(article("777", "888", body, "2000"), `data-virtualized="false">`,
			`data-virtualized="false"><span>Facebook Facebook Facebook</span>`, 1)
		got := parseHTML(t, frag)
		if len(got) != 1 || got[0].Text != "" {
			t.Fatalf("UI labels leaked into description: %+v", got)
		}
	}
}

func TestDetailUsesOnlyTargetListingShareURI(t *testing.T) {
	doc := `<script type="application/json">{"items":[
	 {"__typename":"GroupCommerceProductItem","id":"222","share_uri":"https://www.facebook.com/groups/123/posts/999/"},
	 {"__typename":"GroupCommerceProductItem","id":"777","creation_time":1796971547,
	  "redacted_description":{"text":""},"share_uri":"https://www.facebook.com/groups/123/posts/456/"}
	]}</script>`
	d, ok := ListingPageInGroup(doc, "777", "123")
	if !ok || d.Permalink != "https://www.facebook.com/groups/123/posts/456/" {
		t.Fatalf("wrong listing selected: %+v, %v", d, ok)
	}
	if d, _ := ListingPageInGroup(doc, "777", "321"); d.Permalink != "" {
		t.Fatalf("wrong group accepted: %s", d.Permalink)
	}
}

func TestUnrelatedStoryDoesNotInheritParentURL(t *testing.T) {
	doc := mustParse(t, `<script type="application/json">{"__typename":"Story","post_id":"456",
	 "url":"https://www.facebook.com/groups/123/posts/456/",
	 "other":{"__typename":"Story","post_id":"999","target":{"__typename":"GroupCommerceProductItem","id":"777"}}}</script>`)
	if got := choosePermalink(embeddedPermalinks(doc)["777"], "123"); got != "" {
		t.Fatalf("unrelated story inherited parent URL: %s", got)
	}
}

func TestDetailCanUseTargetListingsOwnStory(t *testing.T) {
	doc := `<script type="application/json">{"__typename":"GroupCommerceProductItem","id":"777",
	 "creation_time":1796971547,"story":{"post_id":"456","url":"https://www.facebook.com/groups/123/permalink/456/"}}</script>`
	d, ok := ListingPageInGroup(doc, "777", "123")
	if !ok || d.Permalink != "https://www.facebook.com/groups/123/posts/456/" {
		t.Fatalf("target story not resolved: %+v", d)
	}
}

func TestFeedRejectsDOMPostLinkFromAnotherGroup(t *testing.T) {
	frag := `<div data-virtualized="false"><a href="/groups/999/posts/456/">unrelated</a></div>`
	if got := ArticlesForGroup(mustParse(t, frag), "123"); len(got) != 0 {
		t.Fatalf("other group leaked into feed: %+v", got)
	}
}

func TestResolvedCommercePhotosUseTheActualPostID(t *testing.T) {
	doc := `<script type="application/json">{"__typename":"GroupCommerceProductItem","id":"777",
	 "creation_time":1796971547,"share_uri":"https://www.facebook.com/groups/123/posts/456/"}
	 {"post_id":"456","photo_image":{"uri":"https://scontent.test/mine.jpg","width":800,"height":800}}
	 {"post_id":"999","photo_image":{"uri":"https://scontent.test/other.jpg","width":800,"height":800}}</script>`
	d, ok := ListingPageInGroup(doc, "777", "123")
	if !ok || len(d.Photos) != 1 || !strings.Contains(d.Photos[0].URL, "mine.jpg") {
		t.Fatalf("wrong post photo ownership: %+v", d.Photos)
	}
}
