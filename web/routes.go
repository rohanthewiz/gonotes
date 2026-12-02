package web

import (
	"gonotes/web/api"
	"gonotes/web/pages/auth"
	"gonotes/web/pages/landing"
	"gonotes/web/pages/setup"

	"github.com/rohanthewiz/rweb"
)

// setupRoutes configures all application routes
func setupRoutes(s *rweb.Server) {
	// Page routes - HTML responses

	// Main landing page (requires authentication via JavaScript)
	s.Get("/", func(ctx rweb.Context) error {
		ctx.Response().SetHeader("Content-Type", "text/html; charset=utf-8")
		page := landing.NewPage()
		return ctx.WriteHTML(page.Render())
	})

	// Login page
	s.Get("/login", func(ctx rweb.Context) error {
		ctx.Response().SetHeader("Content-Type", "text/html; charset=utf-8")
		page := auth.NewLoginPage()
		return ctx.WriteHTML(page.Render())
	})

	// Register page
	s.Get("/register", func(ctx rweb.Context) error {
		ctx.Response().SetHeader("Content-Type", "text/html; charset=utf-8")
		page := auth.NewRegisterPage()
		return ctx.WriteHTML(page.Render())
	})

	// Spoke setup page — upload a hub-exported config to configure sync
	s.Get("/setup", func(ctx rweb.Context) error {
		ctx.Response().SetHeader("Content-Type", "text/html; charset=utf-8")
		page := setup.NewPage()
		return ctx.WriteHTML(page.Render())
	})

	// Health check endpoint
	// s.Get("/health", handlers.HealthCheck)

	// =========================================
	// Authentication routes - public endpoints
	// =========================================
	// Note: JWT middleware is applied globally, but these endpoints don't require auth
	s.Post("/api/v1/auth/register", api.Register) // Create new account
	s.Post("/api/v1/auth/login", api.Login)       // Authenticate user

	// Protected auth routes - handlers check authentication
	s.Get("/api/v1/auth/me", api.GetCurrentUser)     // Get current user profile
	s.Post("/api/v1/auth/refresh", api.RefreshToken) // Refresh JWT token

	// =========================================
	// API v1 routes - JSON responses
	// =========================================
	// Note: Authentication is enforced within handlers via api.GetCurrentUserGUID()
	// This allows handlers to return proper 401 errors with JSON responses

	// Notes CRUD endpoints following RESTful conventions
	s.Post("/api/v1/notes", api.CreateNote)        // Create a new note
	s.Get("/api/v1/notes", api.ListNotes)          // List all notes (with pagination)
	s.Get("/api/v1/notes/search", api.SearchNotes) // Search notes by title (for note linking autocomplete)

	// Advanced search — an SQL-shaped WHERE expression over every note
	// attribute, plus the two endpoints that make it typeable: completions
	// for the text at a cursor, and the field/operator catalog a help panel
	// renders. Registered ahead of /notes/:id so the literal path wins over
	// the id parameter. See web/api/query.go and models/query.go.
	s.Get("/api/v1/notes/query", api.QueryNotes)                  // Run an advanced query
	s.Get("/api/v1/notes/query/complete", api.QueryNotesComplete) // Autocomplete at a cursor position
	s.Get("/api/v1/notes/query/schema", api.QueryNotesSchema)     // Queryable fields, operators, examples
	// Saved (named) queries and recent-query history, kept per user on the
	// server so every browser and the TUI share them. See
	// web/api/saved_queries.go.
	s.Get("/api/v1/notes/query/saved", api.ListSavedQueries)        // Saved queries + history
	s.Post("/api/v1/notes/query/saved", api.SaveQuery)              // Save {name, query}
	s.Delete("/api/v1/notes/query/saved/:id", api.DeleteSavedQuery) // Forget a saved or history row
	s.Post("/api/v1/notes/query/history", api.RecordQueryHistory)   // Record a run in history
	s.Get("/api/v1/notes/:id", api.GetNote)                         // Get a single note by ID
	s.Put("/api/v1/notes/:id", api.UpdateNote)                      // Update a note by ID
	s.Delete("/api/v1/notes/:id", api.DeleteNote)                   // Soft delete a note by ID
	s.Put("/api/v1/notes/:id/flag", api.ToggleNoteFlag)             // Toggle flag on a note
	s.Put("/api/v1/notes/:id/privacy", api.SetNotePrivacy)          // Set is_private (moves the note between databases)

	// Note locks — the mutual-exclusion protocol between editing sessions.
	// One note's lease is acquired, renewed, and released on the same path
	// with three different verbs; the collection read is separate because a
	// list screen wants every lease in one call. See web/api/locks.go.
	s.Post("/api/v1/notes/:id/lock", api.AcquireNoteLock)       // Claim a note for editing (?steal=true to force)
	s.Put("/api/v1/notes/:id/lock", api.RenewNoteLock)          // Heartbeat: extend the lease
	s.Delete("/api/v1/notes/:id/lock", api.ReleaseNoteLock)     // Give the note back
	s.Get("/api/v1/notes/:id/lock", api.GetNoteLock)            // Who holds this note (404 = nobody)
	s.Get("/api/v1/note-locks", api.ListNoteLocks)              // Bulk: every live lease, for list badges
	s.Delete("/api/v1/note-locks", api.ReleaseSessionNoteLocks) // Bulk: ?session_id=… drops that session's leases

	// Categories CRUD endpoints following RESTful conventions
	s.Post("/api/v1/categories", api.CreateCategory)                             // Create a new category
	s.Get("/api/v1/categories", api.ListCategories)                              // List all categories (with pagination)
	s.Get("/api/v1/categories/:id", api.GetCategory)                             // Get a single category by ID
	s.Put("/api/v1/categories/:id", api.UpdateCategory)                          // Update a category by ID
	s.Delete("/api/v1/categories/:id", api.DeleteCategory)                       // Delete a category by ID
	s.Post("/api/v1/categories/:id/subcategories/rename", api.RenameSubcategory) // Rename a subcategory in the definition and every note filed under it

	// Note-Category relationship endpoints
	s.Post("/api/v1/notes/:id/categories/:category_id", api.AddCategoryToNote)        // Add a category to a note
	s.Delete("/api/v1/notes/:id/categories/:category_id", api.RemoveCategoryFromNote) // Remove a category from a note
	s.Put("/api/v1/notes/:id/categories/:category_id", api.UpdateNoteCategory)        // Update subcategories for a note-category relationship
	s.Get("/api/v1/notes/:id/categories", api.GetNoteCategories)                      // Get all categories for a note
	s.Put("/api/v1/notes/:id/categories", api.SetNoteCategories)                      // Replace a note's whole category set in one request
	s.Get("/api/v1/categories/:id/notes", api.GetCategoryNotes)                       // Get all notes for a category
	s.Get("/api/v1/note-category-mappings", api.GetNoteCategoryMappings)              // Bulk: all note-category mappings for search bar

	// =========================================
	// Admin endpoints — require admin role
	// =========================================
	s.Post("/api/v1/admin/invites", api.CreateInviteToken)             // Create invite token
	s.Get("/api/v1/admin/invites", api.ListInviteTokens)               // List invite tokens
	s.Post("/api/v1/admin/export-spoke-config", api.ExportSpokeConfig) // Export spoke config file
	s.Post("/api/v1/admin/sync/compact", api.HubCompact)               // Collapse the hub's change log (global)
	s.Post("/api/v1/admin/backup", api.BackupNow)                      // Back up both databases now
	s.Get("/api/v1/admin/backups", api.ListBackups)                    // Existing backups and the backup settings

	// =========================================
	// Spoke setup endpoints — no auth (first-run)
	// =========================================
	s.Post("/api/v1/setup/apply", api.ApplySpokeConfig) // Apply imported spoke config

	// =========================================
	// Sync endpoints
	// =========================================
	// Used for peer-to-peer synchronization between devices/clients
	s.Get("/api/v1/sync/changes", api.GetUserChanges) // Get user's changes since timestamp

	// Unified sync protocol endpoints — peers pull/push via these
	s.Get("/api/v1/sync/pull", api.PullChanges)     // Pull unsent changes for a peer
	s.Post("/api/v1/sync/push", api.PushChanges)    // Push changes from a peer
	s.Get("/api/v1/sync/snapshot", api.GetSnapshot) // Get full entity snapshot
	s.Get("/api/v1/sync/status", api.GetSyncStatus) // Get sync status with checksum

	// Health check — no auth required, used by peers and monitoring
	s.Get("/api/v1/health", api.HealthCheck)

	// =========================================
	// Summarization (local `claude` CLI)
	// =========================================
	// GET reports whether this host can summarize at all — the CLI lives on the
	// server, not in the browser, so the UI has to ask before offering the
	// feature. POST does one summary and stores nothing.
	s.Get("/api/v1/summarize", api.SummarizeStatus)
	s.Post("/api/v1/summarize", api.Summarize)
	s.Delete("/api/v1/summarize/:id", api.CancelSummarize) // stop a run the page no longer wants

	// =========================================
	// Sync control endpoints (spoke-side UI)
	// =========================================
	// Power the sync status indicator, toggle, and "Sync Now" button
	s.Get("/api/v1/sync/control/status", api.SyncControlStatus)
	s.Post("/api/v1/sync/control/toggle", api.SyncControlToggle)
	s.Post("/api/v1/sync/control/sync-now", api.SyncControlNow)
	// Prompt mode: defer the "sync is due" question, switch how it is asked,
	// and collapse the change log that built up while it went unanswered.
	s.Post("/api/v1/sync/control/snooze", api.SyncControlSnooze)
	s.Post("/api/v1/sync/control/mode", api.SyncControlMode)
	s.Post("/api/v1/sync/control/compact", api.SyncControlCompact)
	s.Get("/api/v1/sync/control/compact", api.SyncControlCompactPreview) // dry run of the POST
	// Items sync parked as needing attention (changes that did not land): the
	// full list behind status.attention, and clearing one or all of them.
	s.Get("/api/v1/sync/control/attention", api.SyncControlAttention)
	s.Get("/api/v1/sync/control/unsynced", api.SyncControlUnsynced) // notes still owed to the hub (list filter)
	s.Post("/api/v1/sync/control/attention/dismiss", api.SyncControlDismissAttention)
}
