// Category and Subcategory Management for GoNotes
// Extracted from app.js to isolate category-specific logic.
// Handles: category CRUD, note-category associations, search filtering
// by category/subcategory, edit form multi-category entries, preview
// category display, and the category manager modal.
//
// Dependencies: Loaded after app.js. Accesses shared internals via
// window.app._internal which app.js exposes before DOMContentLoaded.

(function() {
  'use strict';

  // Lazy accessors for shared internals exposed by app.js.
  // Resolved at call time — app.js's IIFE runs first and sets _internal,
  // then this IIFE runs, and finally DOMContentLoaded triggers init().
  function getState() { return window.app._internal.state; }
  function apiRequest(endpoint, options) { return window.app._internal.apiRequest(endpoint, options); }
  function showToast(message, type) { return window.app._internal.showToast(message, type); }
  function escapeHtml(text) { return window.app._internal.escapeHtml(text); }
  // jsArg: a value as a JS argument inside an inline handler (see app.js).
  function jsArg(value) { return window.app._internal.jsArg(value); }
  function renderNoteList() { return window.app._internal.renderNoteList(); }
  function updateResultCount() { return window.app._internal.updateResultCount(); }
  function updateActiveFilters() { return window.app._internal.updateActiveFilters(); }

  // ============================================
  // Category Loading
  // ============================================

  async function loadCategories() {
    try {
      const response = await apiRequest('/categories');
      if (response && response.data) {
        getState().categories = response.data;
        populateCategorySelect();
        populateSearchCategoryDropdown();
      }
    } catch (error) {
      console.error('Failed to load categories:', error);
    }
  }

  // Fetch all note-category mappings in one bulk call and build a lookup map.
  // The map is keyed by note ID so getFilteredNotes() can check category membership
  // instantly without per-note API calls. Called once on init and after saves.
  async function loadNoteCategoryMappings() {
    try {
      const response = await apiRequest('/note-category-mappings');
      if (response && response.data) {
        // Build lookup: { noteId: [{ categoryId, categoryName, subcategories }] }
        const map = {};
        response.data.forEach(m => {
          if (!map[m.note_id]) {
            map[m.note_id] = [];
          }
          map[m.note_id].push({
            categoryId: m.category_id,
            categoryName: m.category_name,
            subcategories: m.selected_subcategories || []
          });
        });
        getState().noteCategoryMap = map;
        getState().noteCategoryMapLoaded = true;
      }
    } catch (error) {
      console.error('Failed to load note-category mappings:', error);
    }
  }

  // ============================================
  // Category Select / Dropdown Population
  // ============================================

  // Populate the search bar's category dropdown from state.categories.
  // Called after loadCategories() and after saves that may create new categories.
  function populateSearchCategoryDropdown() {
    const select = document.getElementById('search-category-select');
    if (!select) return;

    // Preserve current selection if it still exists
    const currentValue = select.value;

    // Clear and rebuild options — first option is always "All Categories"
    select.innerHTML = '<option value="">All Categories</option>';
    getState().categories.forEach(cat => {
      const option = document.createElement('option');
      option.value = cat.id;
      option.textContent = cat.name;
      select.appendChild(option);
    });

    // Restore selection if the category still exists
    if (currentValue) {
      select.value = currentValue;
    }
  }

  // Populate datalist for category autocomplete in the edit form
  function populateCategorySelect() {
    const datalist = document.getElementById('category-datalist');
    if (!datalist) return;

    datalist.innerHTML = getState().categories.map(cat =>
      `<option value="${escapeHtml(cat.name)}">`
    ).join('');
  }

  // parseCategorySpec reads one comma segment of a category input into a
  // category name and the subcategories named after it: "Work/backend/api" is
  // {name: "Work", subs: ["backend", "api"]}. This is the TUI's notation
  // (models.ParseCategorySpecs), so both single-line inputs accept the same
  // text.
  //
  // One exception keeps older data reachable: the web input used to take "/"
  // literally, so a category may already be named "A/B". A segment that equals
  // an existing category's whole name (case-insensitively) is that category,
  // not "A" with subcategory "B". A NEW name can no longer contain "/"; the
  // TUI never allowed one either.
  function parseCategorySpec(segment) {
    const trimmed = segment.trim();
    const lower = trimmed.toLowerCase();
    if (getState().categories.some(c => c.name.toLowerCase() === lower)) {
      return { name: trimmed, subs: [] };
    }
    const parts = trimmed.split('/').map(p => p.trim());
    const subs = [];
    for (const sub of parts.slice(1)) {
      if (sub && !subs.includes(sub)) subs.push(sub);
    }
    return { name: parts[0], subs: subs };
  }

  // refreshCategorySuggestions rebuilds the shared datalist for what is being
  // typed in a comma-separated category input.
  //
  // A <datalist> filters its options against the input's WHOLE value, so a
  // plain list of names stops matching as soon as a comma is typed ("Work, Pe"
  // is a prefix of no category). Rather than replace the native widget with a
  // custom dropdown, each option is written with the already-typed text in
  // front of it: typing "Work, Pe" offers "Work, Personal", which the browser
  // matches as usual, and picking it fills the whole line. Names already
  // listed earlier in the line are left out.
  //
  // With allowSubcats, a segment containing "/" offers that category's defined
  // subcategories instead ("Work/" → "Work/backend", "Work/api"), skipping
  // any already named in the segment. The batch dialog passes false: it can't
  // set subcategories.
  //
  //   value:   "Work, Personal/ho"
  //             └─ prefix ──────┘└ current segment: category "Personal", partial sub "ho"
  //   options: "Work, Personal/home", "Work, Personal/health", …
  function refreshCategorySuggestions(input, allowSubcats) {
    const datalist = document.getElementById('category-datalist');
    if (!datalist || !input) return;

    const value = input.value;
    const lastComma = value.lastIndexOf(',');
    const segment = value.slice(lastComma + 1);
    // Keep the typed spacing after the comma so every option starts with
    // exactly what is in the box; otherwise "Work,Pe" would not match
    // "Work, Personal".
    const lead = segment.length - segment.trimStart().length;
    const prefix = value.slice(0, lastComma + 1 + lead);
    const current = segment.trimStart();

    const categories = getState().categories;
    let options;

    const slash = current.indexOf('/');
    if (allowSubcats && slash >= 0) {
      const catName = current.slice(0, slash).trim().toLowerCase();
      const cat = categories.find(c => c.name.toLowerCase() === catName);
      const subs = (cat && cat.subcategories) ? cat.subcategories : [];
      // Everything up to the last "/" stays as typed; only the partial
      // subcategory after it is being completed.
      const head = current.slice(0, current.lastIndexOf('/') + 1);
      const named = new Set(head.split('/').slice(1).map(p => p.trim().toLowerCase()));
      options = subs
        .filter(sub => !named.has(sub.toLowerCase()))
        .map(sub => prefix + head + sub);
    } else {
      const named = new Set(value.slice(0, lastComma + 1).split(',')
        .map(seg => parseCategorySpec(seg).name.toLowerCase())
        .filter(Boolean));
      options = categories
        .filter(c => !named.has(c.name.toLowerCase()))
        .map(c => prefix + c.name);
    }

    datalist.innerHTML = options.map(v => `<option value="${escapeHtml(v)}">`).join('');
  }

  // ============================================
  // Search Bar Category Filtering
  // ============================================

  // handleCategoryFilter — called when the search bar category dropdown changes.
  // Reads the selected category ID, looks up subcategories from state.categories,
  // and renders toggleable subcategory chips if the category has any.
  window.app.handleCategoryFilter = function(categoryIdStr) {
    const state = getState();
    if (!categoryIdStr) {
      // "All Categories" selected — clear category filter
      state.filters.categoryId = null;
      state.filters.categoryName = '';
      state.filters.subcategories = [];
      state.filters.subcatMode = 'all';
      renderSubcategoryChips([]);
    } else {
      const categoryId = parseInt(categoryIdStr, 10);
      const cat = state.categories.find(c => c.id === categoryId);
      state.filters.categoryId = categoryId;
      state.filters.categoryName = cat ? cat.name : '';
      state.filters.subcategories = [];
      // The mode resets with the chips: it describes how THESE toggles
      // combine, and a new category starts with none toggled.
      state.filters.subcatMode = 'all';
      // Render subcategory chips from the category definition
      const subcats = (cat && cat.subcategories) ? cat.subcategories : [];
      renderSubcategoryChips(subcats);
    }

    renderNoteList();
    updateResultCount();
    updateActiveFilters();
  };

  // Render toggleable subcategory chips in the search bar.
  // Each chip toggles on/off to narrow results within the selected category.
  //
  // With two or more chips, a leading all/any switch says how toggled chips
  // combine: "all" (AND, the default) or "any" (OR). It is left off for a
  // single chip, where the two rules give the same answer and a control that
  // changes nothing would only invite the question of what it does.
  function renderSubcategoryChips(subcategories) {
    const container = document.getElementById('search-subcats-container');
    if (!container) return;

    container.innerHTML = '';

    if (subcategories.length > 1) {
      const mode = document.createElement('button');
      mode.type = 'button';
      mode.id = 'subcat-mode-toggle';
      mode.className = 'subcat-mode-toggle';
      mode.onclick = () => window.app.toggleSubcategoryMode();
      container.appendChild(mode);
      syncSubcategoryModeToggle();
    }

    subcategories.forEach(sub => {
      const chip = document.createElement('span');
      chip.className = 'subcat-chip';
      chip.textContent = sub;
      chip.onclick = () => window.app.toggleSubcategoryFilter(sub);
      container.appendChild(chip);
    });
  }

  // Label the all/any switch from state. Kept separate from the click handler
  // so a re-render (category change, clear) and a click cannot disagree.
  function syncSubcategoryModeToggle() {
    const btn = document.getElementById('subcat-mode-toggle');
    if (!btn) return;
    const any = getState().filters.subcatMode === 'any';
    // "all of" / "any of" rather than a bare "all" / "any": read left to right
    // with the chips after it, it is a sentence ("any of backend api ops"),
    // and a bare word could pass for one more subcategory name.
    btn.textContent = any ? 'any of' : 'all of';
    btn.classList.toggle('active', any);
    btn.title = any
      ? 'Showing notes with ANY selected subcategory — click for ALL'
      : 'Showing notes with ALL selected subcategories — click for ANY';
  }

  // Flip how toggled subcategory chips combine: all (AND) ⇄ any (OR).
  window.app.toggleSubcategoryMode = function() {
    const state = getState();
    state.filters.subcatMode = state.filters.subcatMode === 'any' ? 'all' : 'any';
    syncSubcategoryModeToggle();

    renderNoteList();
    updateResultCount();
    updateActiveFilters();
  };

  // Toggle a subcategory chip on/off in the search bar filter
  window.app.toggleSubcategoryFilter = function(subcat) {
    const state = getState();
    const idx = state.filters.subcategories.indexOf(subcat);
    if (idx >= 0) {
      state.filters.subcategories.splice(idx, 1);
    } else {
      state.filters.subcategories.push(subcat);
    }

    // Update chip active state in the DOM
    const container = document.getElementById('search-subcats-container');
    if (container) {
      container.querySelectorAll('.subcat-chip').forEach(chip => {
        if (chip.textContent === subcat) {
          chip.classList.toggle('active');
        }
      });
    }

    renderNoteList();
    updateResultCount();
    updateActiveFilters();
  };

  // ============================================
  // Preview Categories
  // ============================================

  // Fetches the note's assigned categories and renders each as a row:
  // [Category Name]  subcat1  subcat2  subcat3
  // Uses bold + primary color for category, muted style for subcategories.
  //
  // The page already holds every note's categories in state.noteCategoryMap
  // (loaded in bulk, refreshed after saves), and the list's rows draw from
  // it, so the preview does too instead of fetching them again for every
  // note selected (N-073). Only before that map has loaded does it fetch, and
  // then it draws only if the same note is still the one shown: a slow
  // answer for the previous selection must not land under the next.
  async function renderPreviewCategories(noteId) {
    const container = document.getElementById('preview-categories');
    container.innerHTML = '';

    let cats;
    const map = getState().noteCategoryMap;
    if (map && getState().noteCategoryMapLoaded) {
      cats = (map[noteId] || []).map(m => ({
        name: m.categoryName,
        selected_subcategories: m.subcategories
      }));
    } else {
      try {
        const resp = await apiRequest(`/notes/${noteId}/categories`, { quiet: true });
        cats = (resp && resp.data) || [];
      } catch (err) {
        console.error('Failed to load preview categories:', err);
        return;
      }
      const current = getState().currentNote;
      if (!current || current.id !== noteId) return; // the selection moved on
    }

    try {
      if (cats.length === 0) return;

      cats.forEach(cat => {
        const row = document.createElement('div');
        row.className = 'preview-cat-row';

        // Bold category label
        const catSpan = document.createElement('span');
        catSpan.className = 'preview-cat-name';
        catSpan.textContent = cat.name;
        row.appendChild(catSpan);

        // Append each selected subcategory as a lighter chip
        const subcats = cat.selected_subcategories || [];
        subcats.forEach(sub => {
          const subSpan = document.createElement('span');
          subSpan.className = 'preview-subcat';
          subSpan.textContent = sub;
          row.appendChild(subSpan);
        });

        container.appendChild(row);
      });
    } catch (err) {
      console.error('Failed to load preview categories:', err);
    }
  }

  // ============================================
  // Multi-Category Edit State
  // ============================================

  // Multi-category editing state.
  // Each Map entry: key = lowercase category name,
  // value = { categoryId, categoryName, selectedSubcats, newSubcategories, isNew }
  let categoryEntries = new Map();         // current editing state
  let originalCategoryEntries = new Map(); // snapshot at edit start (for save diff)

  // Category and subcategory names are identifiers the app stores verbatim, not
  // prose, so every field that types one turns the browser's writing aids off:
  //   autocapitalize - touch keyboards default to sentence case, so a typed
  //                    "work" is submitted as "Work". Nothing downstream lowers
  //                    it again: the name is stored exactly as sent, and while
  //                    this file folds case when matching a typed name against
  //                    an *existing* category, subcategory matching here and the
  //                    server's name lookup are both exact — so a capitalized
  //                    name becomes a second, near-duplicate spelling.
  //   autocorrect    - Safari would "fix" short or invented names (a project
  //                    codename, an abbreviation) into whatever word it prefers.
  //
  // spellcheck is deliberately left ON: it only draws a squiggle, it never edits
  // the value, so it costs nothing here and still catches a genuine typo in a
  // name that is about to be stored verbatim and matched exactly from then on.
  //
  // NAME_INPUT_ATTRS is the markup form (for the template literals below) and
  // setNameInputAttrs is the DOM form (for inputs built with createElement);
  // both exist so the two rendering styles in this file cannot drift apart.
  const NAME_INPUT_ATTRS = 'autocapitalize="off" autocorrect="off"';

  function setNameInputAttrs(el) {
    el.setAttribute('autocapitalize', 'off');
    el.setAttribute('autocorrect', 'off');
  }

  // ============================================
  // Edit Form Category Helpers
  // ============================================

  // onCategoryChange - Called when user types in the category add-input.
  // Only toggles the "(new)" indicator; subcategory rendering is per-entry card.
  window.app.onCategoryChange = function(categoryName) {
    const newIndicator = document.getElementById('new-category-indicator');

    if (!categoryName || !categoryName.trim()) {
      if (newIndicator) newIndicator.style.display = 'none';
      return;
    }

    // The input accepts a comma-separated list (see addCategoryEntry), so the
    // indicator describes the name currently being typed: the last segment.
    const trimmedName = parseCategorySpec(categoryName.split(',').pop()).name;
    if (!trimmedName) {
      if (newIndicator) newIndicator.style.display = 'none';
      return;
    }
    const category = getState().categories.find(c =>
      c.name.toLowerCase() === trimmedName.toLowerCase()
    );

    // Show "(new)" when the typed name doesn't match any existing category
    if (newIndicator) {
      newIndicator.style.display = category ? 'none' : 'inline';
    }
  };

  // ============================================
  // Multi-Category Entry Functions
  // ============================================

  // addCategoryEntry - Read the add-input, validate, add to Map, render card.
  //
  // The input takes a comma-separated list ("Work, Personal") and adds one card
  // per name, matching the TUI's category field (models.ParseCategorySpecCSV).
  // A comma is therefore not allowed inside a category name — the same
  // restriction the TUI and Markdown frontmatter already impose.
  //
  // Each name may carry subcategories in the same notation: "Work/backend"
  // adds (or reuses) the Work card and ticks backend on it. A subcategory the
  // category doesn't define yet is added as a new one, as the card's own
  // "Add subcategory" box would. See parseCategorySpec for the one case where
  // "/" is read literally.
  //
  // Empty segments (trailing or doubled commas) are dropped rather than
  // rejected: they are typos with an obvious intent. A name already on the
  // note is not added twice, but its subcategories are still applied, so
  // "Work/api" on a note that has Work ticks api. The warning toast only fires
  // when nothing at all changed, so "Work, Work, Personal" quietly yields two
  // cards instead of an error.
  window.app.addCategoryEntry = function() {
    const input = document.getElementById('edit-category');
    if (!input) return;

    const specs = input.value.split(',').map(parseCategorySpec).filter(spec => spec.name);
    if (specs.length === 0) {
      showToast('Enter a category name', 'warning');
      return;
    }

    let changed = 0;
    // Cards that already existed and gained a subcategory; re-rendered once
    // at the end so the new ticks show.
    const touched = new Set();
    for (const spec of specs) {
      const key = spec.name.toLowerCase();
      let entry = categoryEntries.get(key);
      const isNewCard = !entry;

      if (isNewCard) {
        // Look up existing category to get id and subcategories
        const existing = getState().categories.find(c => c.name.toLowerCase() === key);
        entry = {
          categoryId: existing ? existing.id : null,
          categoryName: existing ? existing.name : spec.name,
          selectedSubcats: [],
          newSubcategories: [],
          isNew: !existing
        };
        categoryEntries.set(key, entry);
      }

      const subsAdded = applySpecSubcats(key, entry, spec.subs);
      if (isNewCard) {
        renderCategoryEntry(key, entry);
        changed++;
      } else if (subsAdded > 0) {
        touched.add(key);
        changed++;
      }
    }

    if (touched.size > 0) renderAllCategoryEntries();

    if (changed === 0) {
      showToast(specs.length > 1 ? 'Categories already added' : 'Category already added', 'warning');
      return;
    }

    input.value = '';
    refreshCategorySuggestions(input, true);
    const newIndicator = document.getElementById('new-category-indicator');
    if (newIndicator) newIndicator.style.display = 'none';
  };

  // applySpecSubcats ticks the subcategories a spec named on a card, returning
  // how many were newly ticked. A name the category already defines is matched
  // case-insensitively and ticked under its stored spelling, so "Work/API"
  // doesn't create a second "api". An unknown name becomes a new subcategory,
  // saved into the category's definition with the note (saveCategoryAssignments).
  function applySpecSubcats(key, entry, subs) {
    if (!subs || subs.length === 0) return 0;
    const catDef = getState().categories.find(c => c.name.toLowerCase() === key);
    const defined = (catDef && catDef.subcategories) ? catDef.subcategories : [];

    let added = 0;
    for (const sub of subs) {
      const lower = sub.toLowerCase();
      let canonical = defined.find(d => d.toLowerCase() === lower)
        || entry.newSubcategories.find(d => d.toLowerCase() === lower);
      if (!canonical) {
        canonical = sub;
        entry.newSubcategories.push(sub);
      }
      if (!entry.selectedSubcats.includes(canonical)) {
        entry.selectedSubcats.push(canonical);
        added++;
      }
    }
    return added;
  }

  // removeCategoryEntry - Remove from Map and DOM
  window.app.removeCategoryEntry = function(key) {
    categoryEntries.delete(key);
    const card = document.getElementById('cat-entry-' + CSS.escape(key));
    if (card) card.remove();
  };

  // renderCategoryEntry - Build DOM for one entry card and append to container
  function renderCategoryEntry(key, entry) {
    const container = document.getElementById('category-entries-container');
    if (!container) return;

    const card = document.createElement('div');
    card.className = 'category-entry';
    card.id = 'cat-entry-' + key;

    // Header row: name + new indicator + remove button
    const header = document.createElement('div');
    header.className = 'category-entry-header';

    const nameSpan = document.createElement('span');
    nameSpan.className = 'category-entry-name';
    nameSpan.textContent = entry.categoryName;
    if (entry.isNew) {
      const indicator = document.createElement('span');
      indicator.className = 'new-indicator';
      indicator.style.marginLeft = '6px';
      indicator.textContent = '(new)';
      nameSpan.appendChild(indicator);
    }
    header.appendChild(nameSpan);

    const removeBtn = document.createElement('button');
    removeBtn.type = 'button';
    removeBtn.className = 'category-entry-remove';
    removeBtn.innerHTML = '&times;';
    removeBtn.onclick = () => window.app.removeCategoryEntry(key);
    header.appendChild(removeBtn);

    card.appendChild(header);

    // Subcategory section
    const subcatsDiv = document.createElement('div');
    subcatsDiv.className = 'category-entry-subcats';

    // Find existing category definition to get available subcats
    const catDef = getState().categories.find(c => c.name.toLowerCase() === key);
    const availableSubcats = (catDef && catDef.subcategories) ? catDef.subcategories : [];

    if (availableSubcats.length > 0) {
      // Render checkbox for each defined subcategory
      const selectDiv = document.createElement('div');
      selectDiv.className = 'subcat-select';

      availableSubcats.forEach(subcat => {
        const label = document.createElement('label');
        label.className = 'subcat-checkbox-label';
        const isSelected = entry.selectedSubcats.includes(subcat);

        label.innerHTML = `
          <input type="checkbox" class="subcat-checkbox" value="${escapeHtml(subcat)}"
                 ${isSelected ? 'checked' : ''}
                 onchange="app.toggleEntrySubcat(${jsArg(key)}, ${jsArg(subcat)}, this.checked)">
          <span>${escapeHtml(subcat)}</span>
        `;
        selectDiv.appendChild(label);
      });

      // Also render any new subcats that were dynamically added
      entry.newSubcategories.forEach(subcat => {
        const label = document.createElement('label');
        label.className = 'subcat-checkbox-label new-subcat';
        const isSelected = entry.selectedSubcats.includes(subcat);

        label.innerHTML = `
          <input type="checkbox" class="subcat-checkbox" value="${escapeHtml(subcat)}"
                 ${isSelected ? 'checked' : ''}
                 onchange="app.toggleEntrySubcat(${jsArg(key)}, ${jsArg(subcat)}, this.checked)">
          <span>${escapeHtml(subcat)} <em>(new)</em></span>
        `;
        selectDiv.appendChild(label);
      });

      subcatsDiv.appendChild(selectDiv);
    } else if (entry.newSubcategories.length > 0) {
      // No existing subcats but has new ones — render them
      const selectDiv = document.createElement('div');
      selectDiv.className = 'subcat-select';

      entry.newSubcategories.forEach(subcat => {
        const label = document.createElement('label');
        label.className = 'subcat-checkbox-label new-subcat';
        const isSelected = entry.selectedSubcats.includes(subcat);

        label.innerHTML = `
          <input type="checkbox" class="subcat-checkbox" value="${escapeHtml(subcat)}"
                 ${isSelected ? 'checked' : ''}
                 onchange="app.toggleEntrySubcat(${jsArg(key)}, ${jsArg(subcat)}, this.checked)">
          <span>${escapeHtml(subcat)} <em>(new)</em></span>
        `;
        selectDiv.appendChild(label);
      });

      subcatsDiv.appendChild(selectDiv);
    }

    // New subcategory input row for this entry
    const newSubcatRow = document.createElement('div');
    newSubcatRow.className = 'new-subcat-input';

    const newSubcatInput = document.createElement('input');
    newSubcatInput.type = 'text';
    newSubcatInput.className = 'edit-input subcat-input';
    newSubcatInput.placeholder = 'Add subcategory...';
    // Subcategory names are identifiers, not prose. Touch keyboards capitalize the
    // first letter of a text field by default, which would turn "backend" into
    // "Backend" and split one subcategory into two spellings of the same thing.
    setNameInputAttrs(newSubcatInput);
    newSubcatInput.onkeypress = function(e) {
      if (e.key === 'Enter') {
        e.preventDefault();
        window.app.addNewSubcatToEntry(key, this);
      }
    };

    const addSubcatBtn = document.createElement('button');
    addSubcatBtn.type = 'button';
    addSubcatBtn.className = 'btn btn-secondary btn-sm';
    addSubcatBtn.textContent = 'Add';
    addSubcatBtn.onclick = function() {
      window.app.addNewSubcatToEntry(key, newSubcatInput);
    };

    newSubcatRow.appendChild(newSubcatInput);
    newSubcatRow.appendChild(addSubcatBtn);
    subcatsDiv.appendChild(newSubcatRow);

    card.appendChild(subcatsDiv);
    container.appendChild(card);
  }

  // renderAllCategoryEntries - Clear container and render all entries from Map
  function renderAllCategoryEntries() {
    const container = document.getElementById('category-entries-container');
    if (!container) return;
    container.innerHTML = '';

    categoryEntries.forEach((entry, key) => {
      renderCategoryEntry(key, entry);
    });

    // Keep the collapsed "N categories" strip in the edit header honest
    if (window.app._updateEditMetaSummary) window.app._updateEditMetaSummary();
  }

  // toggleEntrySubcat - Update a specific entry's selectedSubcats list
  window.app.toggleEntrySubcat = function(catKey, subcat, checked) {
    const entry = categoryEntries.get(catKey);
    if (!entry) return;

    if (checked) {
      if (!entry.selectedSubcats.includes(subcat)) {
        entry.selectedSubcats.push(subcat);
      }
    } else {
      entry.selectedSubcats = entry.selectedSubcats.filter(s => s !== subcat);
    }
  };

  // addNewSubcatToEntry - Add a new subcategory to a specific entry
  window.app.addNewSubcatToEntry = function(catKey, inputEl) {
    const entry = categoryEntries.get(catKey);
    if (!entry || !inputEl) return;

    const value = inputEl.value.trim();
    if (!value) return;

    // Check for duplicates in both existing and new subcategories
    const catDef = getState().categories.find(c => c.name.toLowerCase() === catKey);
    const existingSubcats = (catDef && catDef.subcategories) ? catDef.subcategories : [];

    if (existingSubcats.includes(value) || entry.newSubcategories.includes(value)) {
      showToast('Subcategory already exists', 'warning');
      return;
    }

    // Add to the entry's new subcategories and select it
    entry.newSubcategories.push(value);
    entry.selectedSubcats.push(value);

    inputEl.value = '';

    // Re-render this entry card to show the new subcategory checkbox
    const card = document.getElementById('cat-entry-' + CSS.escape(catKey));
    if (card) card.remove();
    renderCategoryEntry(catKey, entry);

    showToast(`Subcategory "${value}" added`, 'success');
  };

  // clearCategoryEntries - Reset both Maps and clear the container
  function clearCategoryEntries() {
    categoryEntries.clear();
    originalCategoryEntries.clear();
    const container = document.getElementById('category-entries-container');
    if (container) container.innerHTML = '';
    const newIndicator = document.getElementById('new-category-indicator');
    if (newIndicator) newIndicator.style.display = 'none';
    const catInput = document.getElementById('edit-category');
    if (catInput) catInput.value = '';
    if (window.app._updateEditMetaSummary) window.app._updateEditMetaSummary();
  }

  // snapshotCategoryEntries returns the form's category cards as plain data,
  // for app.js's unsaved-edit check and local drafts. The shape is canonical —
  // cards ordered by key, subcategory selections sorted — so two snapshots of
  // the same cards compare equal as JSON however they were built: the card
  // order follows insertion, and the server already treats a selection as a
  // set (categoryAssignmentsChanged sorts for the same reason).
  function snapshotCategoryEntries() {
    return [...categoryEntries.entries()]
      .sort((a, b) => (a[0] < b[0] ? -1 : a[0] > b[0] ? 1 : 0))
      .map(([, entry]) => ({
        categoryId: entry.categoryId,
        categoryName: entry.categoryName,
        selectedSubcats: entry.selectedSubcats.slice().sort(),
        newSubcategories: entry.newSubcategories.slice(),
        isNew: !!entry.isNew
      }));
  }

  // restoreCategoryEntries replaces the cards with a draft's. The draft may be
  // days old, so each card is re-resolved against the categories as they are
  // now: by id first, then by name (a category the draft was going to create
  // may have been created since, elsewhere). One that resolves to nothing is
  // created on save, as a card typed fresh would be.
  //
  // originalCategoryEntries is left alone: it is what the server holds for
  // this note, and saveCategoryAssignments diffs against it.
  function restoreCategoryEntries(list) {
    const cats = getState().categories || [];
    categoryEntries.clear();
    (list || []).forEach(saved => {
      if (!saved || !saved.categoryName) return;
      const lower = saved.categoryName.toLowerCase();
      const existing = (saved.categoryId && cats.find(c => c.id === saved.categoryId)) ||
        cats.find(c => c.name.toLowerCase() === lower);
      const name = existing ? existing.name : saved.categoryName;
      categoryEntries.set(name.toLowerCase(), {
        categoryId: existing ? existing.id : null,
        categoryName: name,
        selectedSubcats: (saved.selectedSubcats || []).slice(),
        newSubcategories: (saved.newSubcategories || []).slice(),
        isNew: !existing
      });
    });
    renderAllCategoryEntries();
  }

  // ============================================
  // Edit Note Category Loading
  // ============================================

  // Fetch note's categories from API and populate multi-category entries.
  // Called from editNote() after the form is shown.
  async function loadEditNoteCategories(noteId) {
    try {
      const resp = await apiRequest(`/notes/${noteId}/categories`);
      if (resp && resp.data && resp.data.length > 0) {
        // Populate both Maps from all categories assigned to this note
        resp.data.forEach(noteCategory => {
          const key = noteCategory.name.toLowerCase();
          const entry = {
            categoryId: noteCategory.id,
            categoryName: noteCategory.name,
            selectedSubcats: (noteCategory.selected_subcategories || []).slice(),
            newSubcategories: [],
            isNew: false
          };
          categoryEntries.set(key, entry);
          // Deep copy for original state so save can compute diff
          originalCategoryEntries.set(key, {
            categoryId: entry.categoryId,
            categoryName: entry.categoryName,
            selectedSubcats: entry.selectedSubcats.slice(),
            newSubcategories: [],
            isNew: false
          });
        });
        renderAllCategoryEntries();
      }
    } catch (err) {
      console.error('Failed to load note categories:', err);
    }
  }

  // ============================================
  // Save Note Category Assignments
  // ============================================

  // saveCategoryAssignments writes the form's category entries to the note.
  // Called from saveNote() after the note itself is saved.
  //
  // Two phases:
  //   1. catalog: create categories typed as new, and merge newly typed
  //      subcategories into an existing category's definition. These are
  //      writes to the category, not to this note, so they stay per-category.
  //   2. links: one PUT /notes/:id/categories carrying the complete set. The
  //      server diffs it against the stored links (add / re-select / remove),
  //      leaves identical links untouched, and records one sync change.
  //
  // Phase 2 used to be one POST, PUT or DELETE per link, so a comma-separated
  // "Work, Personal, Ideas" cost three round trips. It is now always one, and
  // it is skipped when the entries match what was loaded.
  async function saveCategoryAssignments(savedNoteId) {
    const state = getState();

    for (const entry of categoryEntries.values()) {
      if (entry.isNew && !entry.categoryId) {
        const createResp = await apiRequest('/categories', {
          method: 'POST',
          body: JSON.stringify({
            name: entry.categoryName,
            subcategories: entry.newSubcategories.length > 0 ? entry.newSubcategories : []
          })
        });
        if (createResp && createResp.data) {
          entry.categoryId = createResp.data.id;
          showToast(`Category "${entry.categoryName}" created`, 'success');
        }
      } else if (entry.newSubcategories.length > 0 && entry.categoryId) {
        // Merge new subcategories into existing category definition
        const catDef = state.categories.find(c => c.id === entry.categoryId);
        const existingSubcats = (catDef && catDef.subcategories) ? catDef.subcategories : [];
        const allSubcats = [...new Set([...existingSubcats, ...entry.newSubcategories])];

        await apiRequest(`/categories/${entry.categoryId}`, {
          method: 'PUT',
          body: JSON.stringify({
            name: entry.categoryName,
            subcategories: allSubcats
          })
        });
      }
    }

    // An entry whose category could not be created has no id and is left out,
    // exactly as the per-link loop used to `continue` past it.
    const assignments = [...categoryEntries.values()]
      .filter(entry => entry.categoryId)
      .map(entry => ({ category_id: entry.categoryId, subcategories: entry.selectedSubcats }));

    if (!categoryAssignmentsChanged(assignments)) return;

    await apiRequest(`/notes/${savedNoteId}/categories`, {
      method: 'PUT',
      body: JSON.stringify({ categories: assignments })
    });
  }

  // categoryAssignmentsChanged reports whether `assignments` differs from what
  // the form loaded (originalCategoryEntries). The server would treat an
  // identical set as a no-op anyway; checking here saves the request on the
  // common save where only the title or body changed.
  //
  // Subcategory order does not count, matching the server's comparison.
  function categoryAssignmentsChanged(assignments) {
    const canon = subs => JSON.stringify((subs || []).slice().sort());
    const original = new Map();
    for (const entry of originalCategoryEntries.values()) {
      original.set(entry.categoryId, canon(entry.selectedSubcats));
    }
    if (original.size !== assignments.length) return true;
    return assignments.some(a =>
      !original.has(a.category_id) || original.get(a.category_id) !== canon(a.subcategories));
  }

  // ============================================
  // Category Manager Modal
  // ============================================

  // Track editing state for categories in the manager modal
  let editingCategoryId = null;
  let editingSubcategories = [];

  window.app.showCategoryManager = function() {
    const modalTitle = document.getElementById('modal-title');
    const modalBody = document.getElementById('modal-body');
    const modalFooter = document.getElementById('modal-footer');

    modalTitle.textContent = 'Manage Categories';

    // Build category manager HTML
    modalBody.innerHTML = `
      <div class="category-manager">
        <div class="category-manager-header">
          <input type="text" id="new-category-name" placeholder="New category name..." ${NAME_INPUT_ATTRS} />
          <button class="btn btn-primary" onclick="app.createCategory()">Add</button>
        </div>
        <div class="category-list" id="category-list">
          ${renderCategoryList()}
        </div>
      </div>
    `;

    // Hide default footer buttons, we handle actions inline
    modalFooter.innerHTML = `
      <button class="btn btn-secondary" onclick="app.closeModal()">Close</button>
    `;

    document.getElementById('modal-overlay').classList.add('open');

    // Focus the input
    document.getElementById('new-category-name').focus();
  };

  function renderCategoryList() {
    const state = getState();
    if (state.categories.length === 0) {
      return '<div class="empty-categories">No categories yet. Create one above.</div>';
    }

    return state.categories.map(cat => {
      const subcats = cat.subcategories || [];
      const subcatText = subcats.length > 0 ? subcats.join(', ') : 'No subcategories';

      return `
        <div class="category-item" data-category-id="${cat.id}">
          <div class="category-item-header">
            <span class="category-name">${escapeHtml(cat.name)}</span>
            <span class="category-subcats">${escapeHtml(subcatText)}</span>
            <div class="category-actions">
              <button class="btn-edit-cat" onclick="app.editCategory(${cat.id})">Edit</button>
              <button class="btn-delete-cat" onclick="app.deleteCategory(${cat.id})">Delete</button>
            </div>
          </div>
          <div class="category-edit-form" id="category-edit-${cat.id}" style="display: none;">
          </div>
        </div>
      `;
    }).join('');
  }

  window.app.createCategory = async function() {
    const input = document.getElementById('new-category-name');
    const name = input.value.trim();

    if (!name) {
      showToast('Please enter a category name', 'error');
      return;
    }

    try {
      const response = await apiRequest('/categories', {
        method: 'POST',
        body: JSON.stringify({ name: name })
      });

      if (response && response.data) {
        showToast('Category created', 'success');
        input.value = '';
        await loadCategories();
        // Refresh the modal list
        document.getElementById('category-list').innerHTML = renderCategoryList();
      }
    } catch (error) {
      showToast('Failed to create category', 'error');
    }
  };

  window.app.editCategory = function(categoryId) {
    const state = getState();
    const cat = state.categories.find(c => c.id === categoryId);
    if (!cat) return;

    // Close any other open edit forms
    document.querySelectorAll('.category-edit-form').forEach(form => {
      form.style.display = 'none';
    });

    editingCategoryId = categoryId;
    editingSubcategories = [...(cat.subcategories || [])];

    const editForm = document.getElementById(`category-edit-${categoryId}`);
    editForm.style.display = 'block';
    editForm.innerHTML = `
      <label>Category Name</label>
      <input type="text" id="edit-cat-name-${categoryId}" value="${escapeHtml(cat.name)}" ${NAME_INPUT_ATTRS} />

      <label>Subcategories</label>
      <div class="subcategory-tags" id="subcategory-tags-${categoryId}">
        ${renderSubcategoryTags(categoryId)}
      </div>
      <div class="subcategory-input-group">
        <input type="text" id="new-subcat-${categoryId}" placeholder="Add subcategory..." ${NAME_INPUT_ATTRS}
               onkeypress="if(event.key==='Enter'){app.addSubcategory(${categoryId}); event.preventDefault();}" />
        <button class="btn btn-secondary" onclick="app.addSubcategory(${categoryId})">Add</button>
      </div>

      <div class="category-edit-actions">
        <button class="btn btn-secondary" onclick="app.cancelEditCategory(${categoryId})">Cancel</button>
        <button class="btn btn-primary" onclick="app.saveCategory(${categoryId})">Save</button>
      </div>
    `;
  };

  function renderSubcategoryTags(categoryId) {
    if (editingSubcategories.length === 0) {
      return '<span class="text-muted" style="font-size: var(--font-size-xs);">None</span>';
    }

    // The name itself is the rename control (click it, or focus it and press
    // Enter): a separate pencil button per tag would double the row's clutter
    // for an action taken rarely. × stays the remove.
    return editingSubcategories.map((subcat, index) => `
      <span class="subcategory-tag">
        <span class="subcategory-tag-name" role="button" tabindex="0"
              title="Rename (notes filed under it follow)"
              onclick="app.renameSubcategory(${categoryId}, ${index})"
              onkeydown="if(event.key==='Enter'){app.renameSubcategory(${categoryId}, ${index}); event.preventDefault();}">${escapeHtml(subcat)}</span>
        <button onclick="app.removeSubcategory(${categoryId}, ${index})" title="Remove from the list (notes keep it)">&times;</button>
      </span>
    `).join('');
  }

  function rerenderSubcategoryTags(categoryId) {
    const tags = document.getElementById(`subcategory-tags-${categoryId}`);
    if (tags) tags.innerHTML = renderSubcategoryTags(categoryId);
  }

  // renameSubcategory turns one tag into an inline input. Enter commits, Escape
  // or leaving the field cancels.
  //
  // A rename of a SAVED subcategory is not staged with the form's other edits:
  // it runs at once through POST /categories/:id/subcategories/rename, because
  // it refiles notes, which only the server can do (models.RenameSubcategory).
  // The staged list then follows it, so the form's later Save (a PUT of the
  // whole definition) carries the new name rather than reverting it. A name
  // added in this form and not saved yet belongs to no note, so renaming it
  // only edits the staged list.
  window.app.renameSubcategory = function(categoryId, index) {
    const tags = document.getElementById(`subcategory-tags-${categoryId}`);
    const tag = tags && tags.querySelectorAll('.subcategory-tag')[index];
    const from = editingSubcategories[index];
    if (!tag || from === undefined) return;

    tag.innerHTML = `<input type="text" class="subcat-rename-input" ${NAME_INPUT_ATTRS} />`;
    const input = tag.querySelector('input');
    input.value = from;
    input.size = Math.max(from.length + 2, 8);

    let done = false;
    const finish = (commit) => {
      if (done) return;
      done = true;
      if (commit) commitSubcategoryRename(categoryId, from, input.value);
      else rerenderSubcategoryTags(categoryId);
    };
    input.addEventListener('keydown', (e) => {
      // Stop the modal's document-level Escape handler from closing the whole
      // manager: Escape here means "leave this field", not "leave the dialog".
      e.stopPropagation();
      if (e.key === 'Enter') { e.preventDefault(); finish(true); }
      else if (e.key === 'Escape') { e.preventDefault(); finish(false); }
    });
    input.addEventListener('blur', () => finish(false));
    input.focus();
    input.select();
  };

  // renameInStaged replaces `from` with `to` in the staged list, dropping it
  // instead when `to` is already there (the server merges the same way).
  function renameInStaged(from, to) {
    const hasTo = editingSubcategories.includes(to);
    editingSubcategories = editingSubcategories
      .filter(s => !(s === from && hasTo))
      .map(s => (s === from ? to : s));
  }

  async function commitSubcategoryRename(categoryId, from, rawTo) {
    const to = (rawTo || '').trim();
    if (!to || to === from) {
      rerenderSubcategoryTags(categoryId);
      return;
    }
    // "/" and "," separate names in the category inputs ("Work/backend,
    // Personal"), so a name holding one could never be typed back.
    if (/[\/,]/.test(to)) {
      showToast('A subcategory name cannot contain "/" or ","', 'warning');
      rerenderSubcategoryTags(categoryId);
      return;
    }

    const cat = getState().categories.find(c => c.id === categoryId);
    const saved = cat && (cat.subcategories || []).includes(from);
    if (!saved) {
      renameInStaged(from, to);
      rerenderSubcategoryTags(categoryId);
      return;
    }

    try {
      const resp = await apiRequest(`/categories/${categoryId}/subcategories/rename`, {
        method: 'POST',
        body: JSON.stringify({ from: from, to: to })
      });
      const n = (resp && resp.data && resp.data.notes_changed) || 0;
      renameInStaged(from, to);
      rerenderSubcategoryTags(categoryId);
      await loadCategories();
      await loadNoteCategoryMappings();
      // The row header above the open form lists the saved subcategories;
      // refresh just that text, since re-rendering the list would close the
      // form and drop any other staged edits.
      const updated = getState().categories.find(c => c.id === categoryId);
      const row = document.querySelector(`.category-item[data-category-id="${categoryId}"] .category-subcats`);
      if (row && updated) {
        const subs = updated.subcategories || [];
        row.textContent = subs.length > 0 ? subs.join(', ') : 'No subcategories';
      }
      showToast(`Renamed ${from} → ${to}` +
        (n === 1 ? ' (1 note refiled)' : n > 1 ? ` (${n} notes refiled)` : ''), 'success');
    } catch (error) {
      // apiRequest already toasted the server's reason.
      rerenderSubcategoryTags(categoryId);
    }
  }

  window.app.addSubcategory = function(categoryId) {
    const input = document.getElementById(`new-subcat-${categoryId}`);
    const value = input ? input.value.trim() : '';

    if (!value) return;

    if (editingSubcategories.includes(value)) {
      showToast('Subcategory already exists', 'warning');
      return;
    }

    editingSubcategories.push(value);
    input.value = '';

    // Re-render tags
    const tagsContainer = document.getElementById(`subcategory-tags-${categoryId}`);
    if (tagsContainer) {
      tagsContainer.innerHTML = renderSubcategoryTags(categoryId);
    }
  };

  window.app.removeSubcategory = function(categoryId, index) {
    editingSubcategories.splice(index, 1);
    document.getElementById(`subcategory-tags-${categoryId}`).innerHTML = renderSubcategoryTags(categoryId);
  };

  window.app.cancelEditCategory = function(categoryId) {
    const editForm = document.getElementById(`category-edit-${categoryId}`);
    editForm.style.display = 'none';
    editingCategoryId = null;
    editingSubcategories = [];
  };

  window.app.saveCategory = async function(categoryId) {
    const nameInput = document.getElementById(`edit-cat-name-${categoryId}`);
    const name = nameInput.value.trim();

    if (!name) {
      showToast('Category name is required', 'error');
      return;
    }

    try {
      // The description travels along although this form doesn't edit it:
      // PUT /categories/:id rewrites every column from the body, so leaving it
      // out would erase a description set elsewhere.
      const current = getState().categories.find(c => c.id === categoryId);
      const payload = {
        name: name,
        description: (current && current.description) || null,
        subcategories: editingSubcategories
      };

      const response = await apiRequest(`/categories/${categoryId}`, {
        method: 'PUT',
        body: JSON.stringify(payload)
      });

      if (response && response.data) {
        showToast('Category updated', 'success');
        await loadCategories();
        document.getElementById('category-list').innerHTML = renderCategoryList();
        editingCategoryId = null;
        editingSubcategories = [];
      }
    } catch (error) {
      showToast('Failed to update category', 'error');
    }
  };

  window.app.deleteCategory = async function(categoryId) {
    const state = getState();
    const cat = state.categories.find(c => c.id === categoryId);
    if (!cat) return;

    if (!confirm(`Are you sure you want to delete the category "${cat.name}"?`)) {
      return;
    }

    try {
      await apiRequest(`/categories/${categoryId}`, {
        method: 'DELETE'
      });

      showToast('Category deleted', 'success');
      await loadCategories();
      document.getElementById('category-list').innerHTML = renderCategoryList();
    } catch (error) {
      showToast('Failed to delete category', 'error');
    }
  };

  // ============================================
  // Category Init (called by app.js init)
  // ============================================

  // Set up category input handlers in the edit form.
  // Called from app.js init() after DOM is ready.
  function initCategoryHandlers() {
    const categoryInput = document.getElementById('edit-category');
    if (categoryInput) {
      let categoryDebounceTimer;
      categoryInput.addEventListener('input', function() {
        // Not debounced: the datalist must match what is in the box by the
        // time the browser draws its dropdown for this keystroke.
        refreshCategorySuggestions(this, true);
        clearTimeout(categoryDebounceTimer);
        categoryDebounceTimer = setTimeout(() => {
          window.app.onCategoryChange(this.value);
        }, 150); // Short debounce for responsive feel
      });
      // Also trigger on blur to finalize indicator
      categoryInput.addEventListener('blur', function() {
        clearTimeout(categoryDebounceTimer);
        window.app.onCategoryChange(this.value);
      });
      // Enter key triggers addCategoryEntry for quick keyboard-driven workflow
      categoryInput.addEventListener('keypress', function(e) {
        if (e.key === 'Enter') {
          e.preventDefault();
          window.app.addCategoryEntry();
        }
      });
    }
  }

  // ============================================
  // Expose Functions for app.js
  // ============================================

  // Prefixed with underscore to distinguish from user-facing window.app methods.
  // Called internally by app.js during init, save, edit, preview, etc.
  window.app._loadCategories = loadCategories;
  window.app._loadNoteCategoryMappings = loadNoteCategoryMappings;
  window.app._renderPreviewCategories = renderPreviewCategories;
  window.app._clearCategoryEntries = clearCategoryEntries;
  window.app._snapshotCategoryEntries = snapshotCategoryEntries;
  window.app._restoreCategoryEntries = restoreCategoryEntries;
  window.app._renderAllCategoryEntries = renderAllCategoryEntries;
  window.app._renderSubcategoryChips = renderSubcategoryChips;
  window.app._loadEditNoteCategories = loadEditNoteCategories;
  window.app._saveCategoryAssignments = saveCategoryAssignments;
  window.app._initCategoryHandlers = initCategoryHandlers;
  window.app._refreshCategorySuggestions = refreshCategorySuggestions;
  window.app._parseCategorySpec = parseCategorySpec;

})();