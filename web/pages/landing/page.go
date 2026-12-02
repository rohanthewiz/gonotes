package landing

import (
	"github.com/rohanthewiz/cats/buildbadge"
	"github.com/rohanthewiz/element"
	"gonotes/web/static"
)

// Page represents the main landing page with the three-pane layout
type Page struct {
	Title string
}

// NewPage creates a new landing page instance
func NewPage() Page {
	return Page{
		Title: "GoNotes - Your Knowledge Base",
	}
}

// Render generates the complete HTML for the landing page
func (p Page) Render() string {
	b := element.NewBuilder()

	// HTML document structure
	b.Html("lang", "en").R(
		p.renderHead(b),
		p.renderBody(b),
	)

	return b.String()
}

func (p Page) renderHead(b *element.Builder) any {
	return b.Head().R(
		b.Meta("charset", "UTF-8"),
		b.Meta("name", "viewport", "content", "width=device-width, initial-scale=1.0"),
		b.Link("rel", "icon", "type", "image/svg+xml", "href",
			`data:image/svg+xml,<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 500 500'><rect width='500' height='500' rx='60' fill='%236b9f7b'/><text x='250' y='310' font-family='-apple-system,BlinkMacSystemFont,Segoe UI,Roboto,sans-serif' font-weight='800' font-size='240' fill='white' text-anchor='middle' letter-spacing='-12'>GN</text><rect x='175' y='370' width='150' height='26' rx='13' fill='white' fill-opacity='.85'/></svg>`),
		b.Title().T(p.Title),
		// Inline theme init — runs before CSS to prevent flash of wrong theme
		b.Script().T(`(function(){var t=localStorage.getItem('gonotes-theme')||'dark-green';document.documentElement.setAttribute('data-theme',t);})()`),
		// Build badge: the commit this binary was built from, shown beside the
		// toolbar logo (see Toolbar) so a stale install or a lagging Mac app
		// bundle is visible at a glance. Head() inlines the badge's styles, the
		// build data and its small script, and is "" for an unknown build.
		//
		// It goes BEFORE app.css deliberately: the package declares its --bb-*
		// colours on :root, and app.css re-points them at the theme variables.
		// Coming later at equal specificity is what lets app.css win.
		b.Text(buildbadge.Head()),
		// CSS
		b.Link("rel", "stylesheet", "href", static.URL("css/app.css")),
		// The rendering libraries are vendored and linked by content hash
		// (scripts/vendor_libs.sh, N-072). They used to come from jsdelivr,
		// marked and mermaid unpinned, so an upstream release changed every
		// install and an offline page rendered nothing.
		//
		// Highlight.js theme, swapped with the app theme: both URLs ride on
		// the link as data attributes, so the swap (inline below, and
		// toggleTheme in app.js) never has to know a path.
		b.Link("rel", "stylesheet", "id", "hljs-theme",
			"href", static.URL("vendor/highlight/styles/github-dark.min.css"),
			"data-dark", static.URL("vendor/highlight/styles/github-dark.min.css"),
			"data-light", static.URL("vendor/highlight/styles/github.min.css")),
		// Update hljs theme link based on saved preference
		b.Script().T(`(function(){var t=localStorage.getItem('gonotes-theme')||'dark-green';if(t!=='dark-green'){var l=document.getElementById('hljs-theme');if(l)l.href=l.getAttribute('data-light');}})();`),
		// Marked.js for Markdown rendering
		b.Script("src", static.URL("vendor/marked/marked.min.js")).R(),
		// DOMPurify for XSS prevention
		b.Script("src", static.URL("vendor/dompurify/purify.min.js")).R(),
		// Highlight.js core - includes JavaScript, TypeScript, HTML, CSS, JSON
		b.Script("src", static.URL("vendor/highlight/highlight.min.js")).R(),
		// Additional language packs not included in highlight.js core
		b.Script("src", static.URL("vendor/highlight/languages/go.min.js")).R(),
		b.Script("src", static.URL("vendor/highlight/languages/python.min.js")).R(),
		b.Script("src", static.URL("vendor/highlight/languages/bash.min.js")).R(),
		b.Script("src", static.URL("vendor/highlight/languages/sql.min.js")).R(),
		// The @msgpack/msgpack script tag that used to sit here is gone on
		// purpose. Its URL (unpkg, "@latest", /dist/msgpack.min.js) has answered
		// 404 since msgpack 3.0 moved the bundle to /dist.umd/ in February 2025,
		// which is before this page first referenced it. So the browser has
		// always sent plain JSON bodies, and the tag's only effect was one
		// failed, render-blocking request per page load. Body encoding is now
		// switched off explicitly in app.js (USE_MSGPACK_ENCODING), where the
		// reasons are given.
		// Mermaid.js for rendering diagrams in ```mermaid code blocks. Deferred:
		// at 3.5 MB it is by far the largest script, and nothing needs it
		// before the first note with a diagram is shown (app.js checks
		// typeof mermaid before every use).
		b.Script("src", static.URL("vendor/mermaid/mermaid.min.js"), "defer", "defer").R(),
	)
}

func (p Page) renderBody(b *element.Builder) any {
	return b.Body().R(
		// Main app container
		b.Div("class", "app-container", "id", "app").R(
			// Top toolbar — includes search, filters, sort, and user controls in one row
			element.RenderComponents(b, Toolbar{}),

			// The "a sync is due" banner. Empty and hidden until the sync
			// client says otherwise (sync.js polls /sync/control/status), and
			// permanently absent on installations with no hub configured.
			//
			// It sits between the toolbar and the panes rather than floating
			// over them because it is a standing condition, not an event: it
			// stays until the user syncs or defers, and a toast that vanished
			// after four seconds would be exactly the reminder that gets
			// missed. See "prompt mode" in models/sync_config.go.
			b.Div("class", "sync-due-banner", "id", "sync-due-banner", "hidden", "hidden").R(),

			// The advanced (SQL) query bar. Hidden until the toolbar's { }
			// button opens it; see AdvancedSearchBar for why it is a row of
			// its own rather than a mode of the plain search input.
			element.RenderComponents(b, AdvancedSearchBar{}),

			// Main content area: note list | splitter | preview. The filters
			// that used to be a third, left-hand pane now live in a row at the
			// top of the note list (see FilterBar).
			b.Div("class", "app-main", "id", "app-main").R(
				element.RenderComponents(b,
					NoteList{},
				),
				// Draggable splitter between notes list and preview panel
				b.Div("class", "panel-splitter", "id", "panel-splitter").R(),
				element.RenderComponents(b,
					PreviewPanel{},
				),
				// Restore handle — only visible in focus mode, fixed on the left edge
				b.Button("class", "focus-restore-handle", "id", "focus-restore-handle",
					"onclick", "app.toggleFocusMode()",
					"title", "Restore normal layout",
					"aria-label", "Restore normal layout").T("›"),
			),

			// Bottom status bar
			element.RenderComponents(b, StatusBar{}),
		),

		// Toast notifications container - empty div needs R() termination
		b.Div("class", "toast-container", "id", "toast-container").R(),

		// Sync + Settings panel behind the toolbar's ⚙ button. Rendered before
		// the shared modal so that, at equal stacking, the modal would still
		// win; app.css also gives it a lower z-index explicitly.
		element.RenderComponents(b, SettingsPanel{}),

		// Modal overlay
		b.Div("class", "modal-overlay", "id", "modal-overlay", "onclick", "app.closeModal()").R(
			b.Div("class", "modal", "id", "modal", "onclick", "event.stopPropagation()").R(
				b.DivClass("modal-header").R(
					b.H2("class", "modal-title", "id", "modal-title").T("Modal"),
					b.ButtonClass("modal-close", "onclick", "app.closeModal()").T("×"),
				),
				// Empty modal body container needs R() termination
				b.Div("class", "modal-body", "id", "modal-body").R(),
				b.Div("class", "modal-footer", "id", "modal-footer").R(
					b.Button("class", "btn btn-secondary", "onclick", "app.closeModal()").T("Cancel"),
					b.Button("class", "btn btn-primary", "id", "modal-confirm", "onclick", "app.confirmModal()").T("Confirm"),
				),
			),
		),

		// Application JavaScript (cache-bust version for development)
		// app.js must load first — it exposes _internal for cats_subcats.js
		b.Script("src", static.URL("js/app.js")).R(),
		b.Script("src", static.URL("js/cats_subcats.js")).R(),
		b.Script("src", static.URL("js/sync.js")).R(),
		b.Script("src", static.URL("js/note_links.js")).R(),
		b.Script("src", static.URL("js/image_embed.js")).R(),
		b.Script("src", static.URL("js/note_search.js")).R(),
		// Advanced (SQL) query bar. Loads after app.js because it drives the
		// note list through _internal, and its own state lives in state.advanced.
		b.Script("src", static.URL("js/advanced_search.js")).R(),
		// Optional Monaco editor for the note body. This small module only wires
		// up the toggle; the actual Monaco library (full build, complete
		// monaco.editor API) is loaded lazily on first activation from the
		// vendored copy embedded in the binary (works offline), falling back
		// to the pinned CDN build. Refresh the vendored copy with
		// scripts/vendor_monaco.sh. Loads after app.js/image_embed.js since
		// it wraps their exposed hooks.
		b.Script("src", static.URL("js/monaco_editor.js")).R(),
		// Summarize buttons (toolbar + edit footer). Last, because it reaches
		// into both app.js (_internal) and monaco_editor.js (the body sync it
		// calls when the optional editor is active).
		b.Script("src", static.URL("js/summarize.js")).R(),
	)
}
