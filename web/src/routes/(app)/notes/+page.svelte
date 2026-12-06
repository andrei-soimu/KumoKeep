<script lang="ts">
	import { beforeNavigate, goto } from '$app/navigation';
	import { page } from '$app/state';
	import { tick } from 'svelte';
	import {
		api,
		ApiError,
		errorMessage,
		formatRelative,
		getLocale,
		Icon,
		m,
		newNoteFor,
		onChange,
		type Note,
		renderNote,
		type NotesOverview,
		wikiTarget
	} from '#lib';

	// The URL holds what is shown: ?note=<id>&notebook=Work&tag=x&q=words
	const params = $derived(page.url.searchParams);
	const openId = $derived(params.get('note') ?? '');
	const notebook = $derived(params.get('notebook') ?? '');
	const tag = $derived(params.get('tag') ?? '');

	let overview = $state<NotesOverview | null>(null);
	let notes = $state<Note[]>([]);
	let loading = $state(true);
	let error = $state('');
	let query = $state(page.url.searchParams.get('q') ?? '');
	let toast = $state<{ text: string; undo?: () => void } | null>(null);
	let toastTimer: ReturnType<typeof setTimeout> | undefined;

	let creatingNotebook = $state(false);
	let creatingNote = $state(false);
	let notebookName = $state('');

	// The open note. `saved` is the text the server has at current.version.
	let current = $state<Note | null>(null);
	let text = $state('');
	let saved = $state('');
	let saving = $state(false);
	let conflict = $state(false);
	let noteError = $state('');
	let mode = $state<'write' | 'preview'>('write');
	let titleValue = $state('');
	let titleInput: HTMLInputElement | undefined = $state();
	let editor: HTMLTextAreaElement | undefined = $state();
	let saveTimer: ReturnType<typeof setTimeout> | undefined;
	let saveRun: Promise<void> | null = null;

	// Links between notes (lib/notelinks.ts): the open note's resolved links
	// (key → note id) and the notes that link to it.
	let links = $state<Record<string, string>>({});
	let linkedFrom = $state<Note[]>([]);

	function setLinks(note: Note, from?: Note[]) {
		links = Object.fromEntries((note.links ?? []).map((l) => [l.key, l.id]));
		if (from) linkedFrom = from;
	}

	const dirty = $derived(current !== null && text !== saved);
	const status = $derived(saving ? m.notes_saving() : dirty ? m.notes_unsaved() : m.notes_saved());

	function setParams(changes: Record<string, string>) {
		const p = new URLSearchParams(page.url.searchParams.toString());
		for (const [k, v] of Object.entries(changes)) {
			if (v) p.set(k, v);
			else p.delete(k);
		}
		const qs = p.toString();
		return goto(qs ? `?${qs}` : page.url.pathname, { replace: true, reset: false });
	}

	function showToast(t: string, undo?: () => void) {
		clearTimeout(toastTimer);
		toast = { text: t, undo };
		toastTimer = setTimeout(() => (toast = null), 6000);
	}

	// ---- List and filters ----

	let listSeq = 0;
	async function loadList(quiet = false) {
		const seq = ++listSeq;
		if (!quiet) loading = true;
		try {
			const [ov, res] = await Promise.all([
				api.notes.overview(),
				api.notes.list({ q: query.trim(), notebook, tag })
			]);
			if (seq !== listSeq) return;
			overview = ov;
			notes = res.notes;
			error = '';
		} catch (err) {
			if (seq === listSeq) error = errorMessage(err);
		} finally {
			if (seq === listSeq) loading = false;
		}
	}

	$effect(() => {
		// Re-read when the filters change.
		void notebook;
		void tag;
		loadList();
	});

	let searchTimer: ReturnType<typeof setTimeout> | undefined;
	function onSearch() {
		clearTimeout(searchTimer);
		searchTimer = setTimeout(() => {
			setParams({ q: query.trim() });
			loadList(true);
		}, 250);
	}

	const notebookTree = $derived(
		(overview?.notebooks ?? []).map((nb) => {
			const parts = nb.path.split('/');
			return { ...nb, name: parts[parts.length - 1], depth: Math.min(parts.length - 1, 4) };
		})
	);

	/** Moves a notebook's folder, sub-notebooks and all, to the trash. */
	async function deleteNotebook(nb: { path: string; name: string }) {
		const inside = (overview?.notebooks ?? [])
			.filter((n) => n.path === nb.path || n.path.startsWith(`${nb.path}/`))
			.reduce((sum, n) => sum + n.count, 0);
		if (!confirm(m.notes_delete_notebook_confirm({ name: nb.name, count: inside }))) return;
		try {
			if (current && (current.notebook === nb.path || current.notebook.startsWith(`${nb.path}/`))) {
				await closeNote();
				await setParams({ note: '' });
			}
			const folder = await api.files.resolve(`/Notes/${nb.path}`);
			await api.files.trash(folder.id);
			const parent = nb.path.includes('/') ? nb.path.slice(0, nb.path.lastIndexOf('/')) : '';
			await setParams({ notebook: parent, tag: '' });
			loadList(true);
			showToast(m.notes_notebook_deleted({ name: nb.name }), async () => {
				toast = null;
				try {
					await api.trash.restore(folder.id);
					await setParams({ notebook: nb.path, tag: '' });
					loadList(true);
				} catch (err) {
					error = errorMessage(err);
				}
			});
		} catch (err) {
			error = errorMessage(err);
		}
	}

	async function createNotebook(e: SubmitEvent) {
		e.preventDefault();
		const name = notebookName.trim();
		if (!name) return;
		try {
			const res = await api.notes.createNotebook(notebook ? `${notebook}/${name}` : name);
			creatingNotebook = false;
			notebookName = '';
			await setParams({ notebook: res.path, tag: '' });
		} catch (err) {
			error = errorMessage(err);
		}
	}

	// ---- The open note ----

	$effect(() => {
		const id = openId;
		if (id && id !== current?.id) openNote(id);
		if (!id && current) closeNote();
	});

	async function openNote(id: string) {
		await flush();
		noteError = '';
		conflict = false;
		try {
			const res = await api.notes.get(id);
			if (openId !== id) return;
			current = res.note;
			text = saved = res.content;
			titleValue = res.note.title;
			setLinks(res.note, res.linked_from);
		} catch (err) {
			current = null;
			noteError = errorMessage(err);
		}
	}

	async function closeNote() {
		await flush();
		current = null;
		text = saved = '';
		links = {};
		linkedFrom = [];
	}

	function onInput() {
		clearTimeout(saveTimer);
		saveTimer = setTimeout(save, 800);
	}

	// save writes the editor's text if it changed; one save runs at a time.
	async function save() {
		clearTimeout(saveTimer);
		if (saveRun) {
			await saveRun;
		}
		if (!current || conflict || text === saved) return;
		const note = current;
		const snapshot = text;
		saving = true;
		saveRun = (async () => {
			try {
				const updated = await api.notes.save(note.id, snapshot, note.version);
				if (current?.id === note.id) {
					current = { ...updated };
					setLinks(updated);
					saved = snapshot;
					noteError = '';
				}
				refreshSoon();
			} catch (err) {
				if (err instanceof ApiError && err.code === 'version_conflict') {
					conflict = true;
				} else {
					noteError = errorMessage(err);
				}
			} finally {
				saving = false;
				saveRun = null;
			}
		})();
		await saveRun;
		if (current?.id === note.id && text !== saved && !conflict) onInput(); // typed meanwhile
	}

	// Images: pasted, dropped or picked, saved next to the note and linked
	// where the cursor is. A placeholder holds the place while it uploads, so
	// typing meanwhile doesn't move it.
	let imageInput: HTMLInputElement | undefined = $state();
	let addingImages = $state(0);
	let placeholderSeq = 0;
	const imageTypes = ['image/png', 'image/jpeg', 'image/gif', 'image/webp', 'image/avif'];

	function imageFiles(list: FileList | null | undefined): File[] {
		return [...(list ?? [])].filter((f) => f.type.startsWith('image/'));
	}

	/** Clipboard images are all called image.png: name them after the time. */
	function imageName(f: File, pasted: boolean): string {
		if (!pasted || (f.name && f.name !== 'image.png')) return f.name;
		const d = new Date();
		const p = (x: number) => String(x).padStart(2, '0');
		const when = `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}.${p(d.getMinutes())}.${p(d.getSeconds())}`;
		return `${m.notes_image_pasted()} ${when}.png`;
	}

	async function addImages(images: File[], pasted = false) {
		const note = current;
		if (!note || conflict || !images.length) return;
		const at = editor ? editor.selectionStart : text.length;
		const end = editor ? editor.selectionEnd : text.length;
		const holders = images.map(() => `![${m.notes_image_adding()}](#adding-${++placeholderSeq})`);
		const before = text.slice(0, at);
		const after = text.slice(end);
		const lead = before && !before.endsWith('\n') ? '\n' : '';
		const tail = after.startsWith('\n') ? '' : '\n';
		const block = lead + holders.join('\n') + tail;
		text = before + block + after;
		await tick();
		editor?.setSelectionRange(at + block.length, at + block.length);
		addingImages += images.length;
		await Promise.all(
			images.map(async (f, i) => {
				let replacement = '';
				try {
					const a = await api.notes.addImage(note.id, f, imageName(f, pasted));
					replacement = `![${a.alt.replace(/[[\]]/g, '')}](${a.link})`;
				} catch (err) {
					noteError = errorMessage(err);
				} finally {
					addingImages--;
				}
				if (current?.id !== note.id) return;
				const pos = text.indexOf(holders[i]);
				if (pos < 0) return; // deleted while uploading
				let cut = holders[i].length;
				if (!replacement && text[pos + cut] === '\n') cut++;
				text = text.slice(0, pos) + replacement + text.slice(pos + cut);
				onInput();
			})
		);
	}

	function onPaste(e: ClipboardEvent) {
		const images = imageFiles(e.clipboardData?.files);
		if (!images.length) return;
		e.preventDefault();
		addImages(images, true);
	}

	function onDrop(e: DragEvent) {
		const images = imageFiles(e.dataTransfer?.files);
		if (!images.length) return;
		e.preventDefault();
		// Put them where they were dropped: focus first, the browser moves the
		// cursor only for text drops.
		editor?.focus();
		addImages(images);
	}

	/** Saves now if needed; used before anything that leaves the note. */
	async function flush() {
		if (dirty || saveRun) await save();
	}

	let refreshTimer: ReturnType<typeof setTimeout> | undefined;
	function refreshSoon() {
		clearTimeout(refreshTimer);
		refreshTimer = setTimeout(() => loadList(true), 600);
	}

	function conflictTitle(title: string) {
		const d = new Date();
		const pad = (n: number) => String(n).padStart(2, '0');
		const date = `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}.${pad(d.getMinutes())}`;
		return m.notes_conflict_copy({ title, date });
	}

	// Keep both: our text becomes a new note next to it, and the editor shows
	// the other version.
	async function keepBoth() {
		if (!current) return;
		try {
			const copy = await api.notes.create(conflictTitle(current.title), current.notebook, text);
			showToast(m.notes_conflict_kept({ title: copy.title }));
			await reload();
		} catch (err) {
			noteError = errorMessage(err);
		}
	}

	async function reload() {
		if (!current) return;
		const res = await api.notes.get(current.id);
		current = res.note;
		text = saved = res.content;
		titleValue = res.note.title;
		setLinks(res.note, res.linked_from);
		conflict = false;
		loadList(true);
	}

	function extOf(path: string) {
		const i = path.lastIndexOf('.');
		return i > path.lastIndexOf('/') ? path.slice(i) : '.md';
	}

	async function rename() {
		const title = titleValue.trim();
		if (!current || !title || title === current.title) {
			if (current) titleValue = current.title;
			return;
		}
		await flush();
		try {
			const moved = await api.files.move(current.id, { name: title + extOf(current.path) }, current.version);
			const path = current.notebook ? `${current.notebook}/${moved.name}` : moved.name;
			current = { ...current, title, path, version: moved.version };
			loadList(true);
		} catch (err) {
			titleValue = current.title;
			noteError = errorMessage(err);
		}
	}

	async function moveTo(target: string) {
		if (!current || target === current.notebook) return;
		await flush();
		try {
			const folder = await api.files.resolve(target ? `/Notes/${target}` : '/Notes');
			const moved = await api.files.move(current.id, { parent_id: folder.id }, current.version);
			current = {
				...current,
				notebook: target,
				path: target ? `${target}/${moved.name}` : moved.name,
				version: moved.version
			};
			loadList(true);
		} catch (err) {
			noteError = errorMessage(err);
		}
	}

	async function deleteNote() {
		if (!current) return;
		await flush();
		const note = current;
		try {
			await api.files.trash(note.id, note.version);
			current = null;
			text = saved = '';
			await setParams({ note: '' });
			loadList(true);
			showToast(m.notes_deleted(), async () => {
				toast = null;
				try {
					await api.trash.restore(note.id);
					await setParams({ note: note.id });
					loadList(true);
				} catch (err) {
					error = errorMessage(err);
				}
			});
		} catch (err) {
			noteError = errorMessage(err);
		}
	}

	async function newNote() {
		if (creatingNote) return; // typing before it opens mustn't make another
		creatingNote = true;
		try {
			await flush();
			const note = await api.notes.create(m.notes_untitled(), notebook);
			// Open it directly (no reload), so the title stays selected.
			current = note;
			text = saved = '';
			titleValue = note.title;
			links = {};
			linkedFrom = [];
			conflict = false;
			noteError = '';
			mode = 'write';
			query = '';
			await setParams({ note: note.id, q: '' });
			loadList(true);
			await tick();
			titleInput?.focus();
			titleInput?.select();
		} catch (err) {
			error = errorMessage(err);
		} finally {
			creatingNote = false;
		}
	}

	function onKeydown(e: KeyboardEvent) {
		if ((e.ctrlKey || e.metaKey) && e.key === 's') {
			e.preventDefault();
			save();
		}
	}

	// Live updates: another device or tab changed something.
	$effect(() =>
		onChange(async () => {
			loadList(true);
			// Show a newer version of the open note, unless we're editing it
			// (then saving reports the conflict).
			if (!current || dirty || saving) return;
			try {
				const res = await api.notes.get(current.id);
				if (current?.id !== res.note.id) return;
				linkedFrom = res.linked_from; // other notes changed
				if (res.note.version !== current.version && !dirty) {
					current = res.note;
					text = saved = res.content;
					titleValue = res.note.title;
				}
				setLinks(res.note); // a linked note may have been made or renamed
			} catch {
				/* gone: the list shows it */
			}
		}, 400)
	);

	beforeNavigate(({ willUnload, cancel }) => {
		if (!dirty) return;
		if (willUnload) {
			cancel(); // the browser asks whether to leave
			return;
		}
		save();
	});

	const collator = $derived(new Intl.Collator(getLocale(), { numeric: true, sensitivity: 'base' }));
	const notebookOptions = $derived(
		[...(overview?.notebooks ?? []).map((n) => n.path)].sort((a, b) => collator.compare(a, b))
	);
	const preview = $derived(
		current && mode === 'preview'
			? renderNote(text, { noteId: current.id, path: current.path, links, missingTitle: m.notes_link_missing() })
			: ''
	);

	// Clicking a link to a note opens it; one to a note that doesn't exist
	// yet makes it (in the linking note's notebook, or at the path written).
	async function onPreviewClick(e: MouseEvent) {
		const a = (e.target as HTMLElement).closest<HTMLAnchorElement>('a.note-link');
		if (!a || !current) return;
		const id = a.dataset.noteId;
		if (id) {
			if (e.ctrlKey || e.metaKey || e.shiftKey || e.button !== 0) return; // a new tab
			e.preventDefault();
			await setParams({ note: id, q: '' });
			return;
		}
		e.preventDefault();
		const { notebook: nb, title } = newNoteFor(a.dataset.noteTarget ?? '', current.notebook);
		try {
			await flush();
			const note = await api.notes.create(title, nb);
			mode = 'write';
			loadList(true);
			await setParams({ note: note.id, q: '' });
		} catch (err) {
			noteError = errorMessage(err);
		}
	}

	function openLinked(e: MouseEvent, id: string) {
		if (e.ctrlKey || e.metaKey || e.shiftKey) return;
		e.preventDefault();
		setParams({ note: id, q: '' });
	}

	// The link picker: from the toolbar, or when "[[" is typed. It inserts
	// [[Title]] (or [[Notebook/Title]] when the title would find another note).
	let picker = $state<{ query: string; brackets: boolean; at: number; end: number; index: number } | null>(null);
	let pickable = $state<Note[]>([]);
	let pickerInput: HTMLInputElement | undefined = $state();
	const pickerMatches = $derived.by(() => {
		if (!picker || !current) return [];
		const q = picker.query.trim().toLowerCase();
		const id = current.id;
		return pickable
			.filter((n) => n.id !== id && (!q || `${n.title} ${n.notebook}`.toLowerCase().includes(q)))
			.slice(0, 8);
	});

	async function openPicker(brackets: boolean) {
		if (!current || conflict) return;
		mode = 'write';
		await tick();
		const at = editor?.selectionStart ?? text.length;
		picker = { query: '', brackets, at, end: brackets ? at : (editor?.selectionEnd ?? at), index: 0 };
		await tick();
		pickerInput?.focus();
		try {
			pickable = (await api.notes.list()).notes;
		} catch (err) {
			noteError = errorMessage(err);
		}
	}

	/** Closes the picker; after a typed "[[", what was typed in it stays. */
	function closePicker(refocus = true) {
		const p = picker;
		if (p?.brackets && p.query) {
			void insertAtPicker(p.query, refocus);
			return;
		}
		picker = null;
		if (refocus && p && editor) {
			editor.focus();
			editor.setSelectionRange(p.at, p.end);
		}
	}

	/** Puts insert where the picker was opened and closes it. */
	async function insertAtPicker(insert: string, refocus = true) {
		const p = picker;
		if (!p) return;
		text = text.slice(0, p.at) + insert + text.slice(p.end);
		picker = null;
		onInput();
		if (!refocus) return;
		await tick();
		editor?.focus();
		editor?.setSelectionRange(p.at + insert.length, p.at + insert.length);
	}

	/** Links to target, a note's title or path or one that doesn't exist yet. */
	function linkTo(target: string) {
		if (picker) void insertAtPicker(picker.brackets ? `${target}]]` : `[[${target}]]`);
	}

	function pickNote(n: Note) {
		if (current) linkTo(wikiTarget(n, current.notebook, pickable));
	}

	/** Typing the closing "]]" finishes the link as typed. */
	function onPickerInput() {
		if (!picker) return;
		picker.index = 0;
		const end = picker.query.indexOf(']]');
		if (end >= 0) linkTo(picker.query.slice(0, end));
	}

	function onPickerKey(e: KeyboardEvent) {
		if (!picker) return;
		if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
			e.preventDefault();
			const n = pickerMatches.length;
			if (n) picker.index = (picker.index + (e.key === 'ArrowDown' ? 1 : n - 1)) % n;
		} else if (e.key === 'Enter') {
			e.preventDefault();
			const n = pickerMatches[Math.min(picker.index, pickerMatches.length - 1)];
			if (n) pickNote(n);
			else if (picker.query.trim()) linkTo(picker.query.trim());
		} else if (e.key === 'Escape') {
			e.preventDefault();
			closePicker();
		}
	}

	/** Typing "[[" (not "![[") opens the picker. */
	function onEditorInput() {
		onInput();
		if (!editor) return;
		const v = editor.value; // `text` may not have caught up yet
		const at = editor.selectionStart;
		if (v.slice(at - 2, at) === '[[' && v[at - 3] !== '!' && v[at - 3] !== '[') openPicker(true);
	}
	const when = (ms: number) => formatRelative(new Date(ms).toISOString());
</script>

<svelte:window onkeydown={onKeydown} />

<div class="notes" class:has-note={!!openId}>
	<aside class="filters" aria-label={m.notes_notebooks()}>
		<button
			type="button"
			class="filter"
			class:active={!notebook && !tag}
			onclick={() => setParams({ notebook: '', tag: '' })}
		>
			<Icon name="note" size={16} /><span class="label">{m.notes_all()}</span>
			{#if overview}<span class="count">{overview.total}</span>{/if}
		</button>

		<div class="group-head">
			<h2>{m.notes_notebooks()}</h2>
			<button
				type="button"
				class="icon-btn small"
				title={m.notes_new_notebook()}
				aria-label={m.notes_new_notebook()}
				onclick={() => (creatingNotebook = !creatingNotebook)}><Icon name="plus" size={16} /></button
			>
		</div>
		{#if creatingNotebook}
			<form class="nb-form" onsubmit={createNotebook}>
				<!-- svelte-ignore a11y_autofocus -->
				<input class="input small" bind:value={notebookName} placeholder={m.notes_notebook_name()} aria-label={m.notes_notebook_name()} autofocus />
				<div class="row">
					<button class="btn btn-primary small" type="submit">{m.notes_create()}</button>
					<button class="btn btn-ghost small" type="button" onclick={() => (creatingNotebook = false)}>{m.notes_cancel()}</button>
				</div>
			</form>
		{/if}
		{#each notebookTree as nb (nb.path)}
			<div class="nb-row">
				<button
					type="button"
					class="filter d{nb.depth}"
					class:active={notebook === nb.path}
					onclick={() => setParams({ notebook: nb.path, tag: '' })}
				>
					<Icon name="folder" size={16} /><span class="label">{nb.name}</span>
					{#if nb.count}<span class="count">{nb.count}</span>{/if}
				</button>
				{#if notebook === nb.path}
					<button
						type="button"
						class="icon-btn small nb-delete"
						title={m.notes_delete_notebook({ name: nb.name })}
						aria-label={m.notes_delete_notebook({ name: nb.name })}
						onclick={() => deleteNotebook(nb)}><Icon name="trash" size={14} /></button
					>
				{/if}
			</div>
		{/each}

		{#if overview?.tags.length}
			<div class="group-head"><h2>{m.notes_tags()}</h2></div>
			<div class="tags">
				{#each overview.tags as t (t.name)}
					<button
						type="button"
						class="tag"
						class:active={tag.toLowerCase() === t.name.toLowerCase()}
						onclick={() => setParams({ tag: tag === t.name ? '' : t.name, notebook: '' })}
						>#{t.name}</button
					>
				{/each}
			</div>
		{/if}
	</aside>

	<section class="list-pane" aria-label={m.notes_list_label()} aria-busy={loading}>
		<div class="list-head">
			<label class="search">
				<span class="sr-only">{m.notes_search_label()}</span>
				<input class="input" type="search" bind:value={query} oninput={onSearch} placeholder={m.notes_search_placeholder()} />
			</label>
			<button type="button" class="btn btn-primary" onclick={newNote} disabled={creatingNote} title={m.notes_new()}>
				<Icon name="plus" size={16} /><span class="new-label">{m.notes_new()}</span>
			</button>
		</div>
		{#if error}<p class="error" role="alert">{error}</p>{/if}
		{#if !loading && notes.length === 0}
			<div class="empty">
				{#if query.trim() || notebook || tag}
					<p class="muted">{m.notes_no_results()}</p>
				{:else}
					<h2>{m.notes_empty_title()}</h2>
					<p class="muted">{m.notes_empty_body()}</p>
				{/if}
			</div>
		{/if}
		<ul class="list">
			{#each notes as n (n.id)}
				<li>
					<a
						class="item"
						class:selected={n.id === openId}
						href={`?${new URLSearchParams({ ...Object.fromEntries(params), note: n.id })}`}
						data-sveltekit-replacestate
						data-sveltekit-reset="false"
					>
						<span class="item-title">{n.id === current?.id ? current.title : n.title}</span>
						<span class="item-text">
							{#if n.match}
								{#each n.match as s, i (i)}{#if s.hit}<mark>{s.text}</mark>{:else}{s.text}{/if}{/each}
							{:else}
								{n.snippet}
							{/if}
						</span>
						<span class="item-meta">
							{#if n.notebook}<span class="nb">{n.notebook}</span>{/if}
							<span>{when(n.mtime_ms)}</span>
						</span>
					</a>
				</li>
			{/each}
		</ul>
	</section>

	<section class="editor-pane">
		{#if current}
			<header class="note-head">
				<button type="button" class="icon-btn back" aria-label={m.notes_back()} onclick={() => setParams({ note: '' })}>
					<Icon name="chevronRight" class="flip" />
				</button>
				<input
					class="title"
					bind:this={titleInput}
					bind:value={titleValue}
					aria-label={m.notes_title_label()}
					onblur={rename}
					onkeydown={(e) => {
						if (e.key === 'Enter') {
							e.preventDefault();
							editor?.focus();
						}
						if (e.key === 'Escape') titleValue = current?.title ?? '';
					}}
				/>
				<span class="status" class:pending={dirty || saving} role="status">{status}</span>
			</header>
			<div class="toolbar">
				<div class="seg" role="group">
					<button type="button" class:on={mode === 'write'} aria-pressed={mode === 'write'} onclick={() => (mode = 'write')}>{m.notes_write()}</button>
					<button type="button" class:on={mode === 'preview'} aria-pressed={mode === 'preview'} onclick={() => {
							mode = 'preview';
							save();
						}}>{m.notes_preview()}</button>
				</div>
				<label class="nb-select">
					<span class="sr-only">{m.notes_notebook_label()}</span>
					<Icon name="folder" size={16} />
					<select class="select small" value={current.notebook} onchange={(e) => moveTo(e.currentTarget.value)}>
						<option value="">{m.notes_top()}</option>
						{#each notebookOptions as nb (nb)}<option value={nb}>{nb}</option>{/each}
					</select>
				</label>
				{#if current.tags.length}
					<span class="note-tags">{#each current.tags as t (t)}<span>#{t}</span>{/each}</span>
				{/if}
				{#if addingImages}<span class="status pending adding" role="status">{m.notes_image_adding()}</span>{/if}
				<span class="tools">
					<button
						type="button"
						class="icon-btn"
						title={m.notes_link_to()}
						aria-label={m.notes_link_to()}
						aria-expanded={picker !== null}
						disabled={conflict}
						onclick={() => (picker ? closePicker() : openPicker(false))}
					>
						<Icon name="link" />
					</button>
					<button
						type="button"
						class="icon-btn"
						title={m.notes_add_image()}
						aria-label={m.notes_add_image()}
						disabled={conflict}
						onclick={() => {
							mode = 'write';
							imageInput?.click();
						}}
					>
						<Icon name="photo" />
					</button>
					<input
						bind:this={imageInput}
						type="file"
						accept={imageTypes.join(',')}
						multiple
						hidden
						onchange={(e) => {
							addImages(imageFiles(e.currentTarget.files));
							e.currentTarget.value = '';
						}}
					/>
					<button type="button" class="icon-btn danger" title={m.notes_delete()} aria-label={m.notes_delete()} onclick={deleteNote}>
						<Icon name="trash" />
					</button>
				</span>
			</div>
			{#if conflict}
				<div class="conflict" role="alert">
					<Icon name="alert" />
					<span>{m.notes_conflict()}</span>
					<button type="button" class="btn small" onclick={keepBoth}>{m.notes_conflict_keep_both()}</button>
					<button type="button" class="btn btn-ghost small" onclick={reload}>{m.notes_conflict_discard()}</button>
				</div>
			{/if}
			{#if noteError}<p class="error" role="alert">{noteError}</p>{/if}
			{#if mode === 'write'}
				<textarea
					bind:this={editor}
					bind:value={text}
					oninput={onEditorInput}
					onblur={() => save()}
					onpaste={onPaste}
					ondrop={onDrop}
					aria-label={m.notes_editor_label()}
					spellcheck="true"
				></textarea>
			{:else}
				<!-- Rendered with raw HTML disabled; see lib/markdown.ts. -->
				<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions (links inside handle keys) -->
				<article class="markdown" onclick={onPreviewClick}>
					{#if text.trim()}{@html preview}{:else}<p class="muted">{m.notes_preview_empty()}</p>{/if}
				</article>
			{/if}
			{#if picker}
				<div
					class="link-picker"
					role="dialog"
					aria-label={m.notes_link_to()}
					onfocusout={(e) => {
						if (!(e.currentTarget as HTMLElement).contains(e.relatedTarget as Node)) closePicker(false);
					}}
				>
					<input
						bind:this={pickerInput}
						class="input small"
						type="search"
						bind:value={picker.query}
						oninput={onPickerInput}
						onkeydown={onPickerKey}
						placeholder={m.notes_link_search()}
						aria-label={m.notes_link_search()}
					/>
					<ul role="listbox" aria-label={m.notes_link_to()}>
						{#each pickerMatches as n, i (n.id)}
							<li role="option" aria-selected={i === picker.index}>
								<button type="button" class:on={i === picker.index} onmousedown={(e) => e.preventDefault()} onclick={() => pickNote(n)}>
									<span class="pick-title">{n.title}</span>
									<span class="pick-nb">{n.notebook || m.notes_top()}</span>
								</button>
							</li>
						{:else}
							{#if picker.query.trim()}
								<li role="option" aria-selected="true">
									<button type="button" class="on" onmousedown={(e) => e.preventDefault()} onclick={() => picker && linkTo(picker.query.trim())}>
										<span class="pick-title">{m.notes_link_new({ title: picker.query.trim() })}</span>
									</button>
								</li>
							{:else}
								<li class="pick-none">{m.notes_link_none()}</li>
							{/if}
						{/each}
					</ul>
				</div>
			{/if}
			{#if linkedFrom.length}
				<footer class="linked-from">
					<span>{m.notes_linked_from()}</span>
					{#each linkedFrom as n (n.id)}
						<a href="?note={encodeURIComponent(n.id)}" onclick={(e) => openLinked(e, n.id)}><Icon name="note" size={14} />{n.title}</a>
					{/each}
				</footer>
			{/if}
		{:else if noteError}
			<p class="error" role="alert">{noteError}</p>
		{:else}
			<div class="placeholder muted"><Icon name="note" size={28} /><p>{m.notes_choose()}</p></div>
		{/if}
	</section>
</div>

{#if toast}
	<div class="toast" role="status">
		<span>{toast.text}</span>
		{#if toast.undo}<button type="button" class="btn btn-ghost" onclick={toast.undo}>{m.notes_undo()}</button>{/if}
	</div>
{/if}

<style>
	.notes {
		display: grid;
		grid-template-columns: 220px minmax(240px, 320px) minmax(0, 1fr);
		height: calc(100vh - 64px);
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
		overflow: hidden;
		background: var(--bg-pane);
	}
	.filters,
	.list-pane {
		border-right: 1px solid var(--line);
		overflow-y: auto;
		min-height: 0;
	}
	.filters {
		padding: 12px 8px;
		display: flex;
		flex-direction: column;
		gap: 2px;
		background: var(--surface);
	}
	.group-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		margin: 14px 8px 4px;
	}
	.group-head h2 {
		font-size: 11px;
		font-weight: 600;
		text-transform: uppercase;
		letter-spacing: 0.06em;
		color: var(--faint);
	}
	.icon-btn.small {
		width: 26px;
		height: 26px;
	}
	.filter {
		display: flex;
		align-items: center;
		gap: 8px;
		width: 100%;
		padding: 6px 8px;
		border: 0;
		border-radius: 6px;
		background: none;
		color: var(--text-2);
		font: 400 13px var(--font);
		text-align: left;
		cursor: pointer;
	}
	.filter:hover {
		background: var(--raised-hover);
		color: var(--text);
	}
	.filter.active {
		background: var(--selected);
		color: var(--text);
	}
	.nb-row {
		position: relative;
	}
	/* Over the count, which the selected notebook's row makes room for. */
	.nb-delete {
		position: absolute;
		right: 4px;
		top: 50%;
		transform: translateY(-50%);
	}
	.nb-row:has(.nb-delete) .filter {
		padding-right: 36px;
	}
	.nb-delete:hover {
		color: var(--danger);
	}
	.filter :global(.icon) {
		color: var(--muted);
	}
	.filter.d1 {
		padding-left: 22px;
	}
	.filter.d2 {
		padding-left: 36px;
	}
	.filter.d3,
	.filter.d4 {
		padding-left: 50px;
	}
	.label {
		flex: 1;
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.count {
		font-size: 12px;
		color: var(--faint);
	}
	.nb-form {
		display: flex;
		flex-direction: column;
		gap: 6px;
		padding: 4px 8px 8px;
	}
	.row {
		display: flex;
		gap: 6px;
	}
	.input.small,
	.select.small {
		height: 32px;
		font-size: 13px;
		padding: 0 10px;
	}
	.btn.small {
		height: 30px;
		padding: 0 10px;
		font-size: 12px;
	}
	.tags {
		display: flex;
		flex-wrap: wrap;
		gap: 4px;
		padding: 0 8px;
	}
	.tag {
		padding: 2px 8px;
		border-radius: 10px;
		border: 1px solid var(--line-strong);
		background: none;
		color: var(--muted);
		font: 400 12px var(--font);
		cursor: pointer;
	}
	.tag:hover,
	.tag.active {
		color: var(--text);
		border-color: var(--accent);
	}
	.tag.active {
		background: var(--selected);
	}

	.list-pane {
		display: flex;
		flex-direction: column;
	}
	.list-head {
		display: flex;
		gap: 8px;
		padding: 12px;
		border-bottom: 1px solid var(--line);
		position: sticky;
		top: 0;
		background: var(--bg-pane);
	}
	.search {
		flex: 1;
		min-width: 0;
	}
	.search .input {
		height: 36px;
		font-size: 13px;
	}
	.list {
		list-style: none;
		margin: 0;
		padding: 0;
	}
	.item {
		display: flex;
		flex-direction: column;
		gap: 3px;
		padding: 10px 14px;
		border-bottom: 1px solid var(--line);
		text-decoration: none;
		color: var(--text-2);
	}
	.item:hover {
		background: var(--surface);
		color: var(--text-2);
	}
	.item.selected {
		background: var(--selected);
	}
	.item-title {
		font-size: 14px;
		font-weight: 600;
		color: var(--text);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.item-text {
		font-size: 12px;
		color: var(--muted);
		display: -webkit-box;
		-webkit-line-clamp: 2;
		line-clamp: 2;
		-webkit-box-orient: vertical;
		overflow: hidden;
	}
	.item-text mark {
		background: rgb(124 167 255 / 0.25);
		color: var(--text);
		border-radius: 2px;
	}
	.item-meta {
		display: flex;
		gap: 8px;
		font-size: 11px;
		color: var(--faint);
	}
	.nb {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.empty {
		padding: 24px 16px;
		display: flex;
		flex-direction: column;
		gap: 8px;
	}
	.empty h2 {
		font-size: 15px;
	}
	.list-pane > .error {
		margin: 12px;
	}

	.editor-pane {
		display: flex;
		flex-direction: column;
		min-width: 0;
		min-height: 0;
		position: relative;
	}
	.markdown :global(a.note-link.missing) {
		color: var(--muted);
		text-decoration-style: dashed;
	}
	.link-picker {
		position: absolute;
		top: 96px;
		right: 20px;
		z-index: 5;
		width: min(340px, calc(100% - 40px));
		background: var(--raised);
		border: 1px solid var(--line-strong);
		border-radius: var(--radius);
		box-shadow: 0 12px 32px rgb(0 0 0 / 0.35);
		padding: 8px;
	}
	.link-picker .input {
		width: 100%;
	}
	.link-picker ul {
		list-style: none;
		margin: 6px 0 0;
		padding: 0;
		max-height: 280px;
		overflow-y: auto;
	}
	.link-picker button {
		display: flex;
		width: 100%;
		gap: 10px;
		justify-content: space-between;
		align-items: baseline;
		padding: 7px 8px;
		border: 0;
		border-radius: calc(var(--radius) - 2px);
		background: none;
		color: var(--text);
		font: inherit;
		text-align: left;
		cursor: pointer;
	}
	.link-picker button:hover,
	.link-picker button.on {
		background: var(--selected);
	}
	.pick-title {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.pick-nb,
	.pick-none {
		color: var(--faint);
		font-size: 12px;
		white-space: nowrap;
	}
	.pick-none {
		padding: 7px 8px;
	}
	.linked-from {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 6px 14px;
		padding: 10px 20px;
		border-top: 1px solid var(--line);
		font-size: 13px;
		color: var(--faint);
	}
	.linked-from a {
		display: inline-flex;
		align-items: center;
		gap: 5px;
		color: var(--text-2);
		text-decoration: none;
	}
	.linked-from a:hover {
		color: var(--text);
		text-decoration: underline;
	}
	.note-head {
		display: flex;
		align-items: center;
		gap: 8px;
		padding: 14px 20px 6px;
	}
	.back {
		display: none;
	}
	.back :global(.flip) {
		transform: scaleX(-1);
	}
	.title {
		flex: 1;
		min-width: 0;
		border: 0;
		background: none;
		color: var(--text);
		font: 700 22px var(--font);
		letter-spacing: -0.01em;
		padding: 4px 6px;
		margin-left: -6px;
		border-radius: 6px;
		outline: none;
	}
	.title:hover {
		background: var(--surface);
	}
	.title:focus {
		background: var(--surface);
		box-shadow: 0 0 0 2px var(--accent-ring);
	}
	.status {
		font-size: 12px;
		color: var(--faint);
		white-space: nowrap;
	}
	.status.pending {
		color: var(--muted);
	}
	.toolbar {
		display: flex;
		align-items: center;
		gap: 10px;
		padding: 4px 20px 10px;
		border-bottom: 1px solid var(--line);
		flex-wrap: wrap;
	}
	.seg {
		display: inline-flex;
		border: 1px solid var(--line-strong);
		border-radius: var(--radius);
		overflow: hidden;
	}
	.seg button {
		border: 0;
		background: none;
		color: var(--muted);
		font: 500 12px var(--font);
		padding: 6px 12px;
		cursor: pointer;
	}
	.seg button.on {
		background: var(--raised-hover);
		color: var(--text);
	}
	.nb-select {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		color: var(--muted);
		min-width: 0;
		flex: 0 1 auto;
	}
	.nb-select .select {
		width: auto;
		min-width: 90px;
		max-width: 220px;
		flex: 1 1 auto;
	}
	.note-tags {
		display: flex;
		gap: 6px;
		font-size: 12px;
		color: var(--muted);
	}
	/* Kept together, on the right of whichever line they end up on. */
	.tools {
		display: inline-flex;
		align-items: center;
		gap: 2px;
		margin-left: auto;
	}
	.adding {
		margin-left: auto;
	}
	.adding + .tools {
		margin-left: 0;
	}
	.icon-btn.danger:hover {
		color: var(--danger);
	}
	.conflict {
		display: flex;
		align-items: center;
		gap: 10px;
		flex-wrap: wrap;
		margin: 12px 20px 0;
		padding: 10px 12px;
		border-radius: var(--radius);
		background: #2a2414;
		color: #f2cf8a;
		font-size: 13px;
	}
	.conflict span {
		flex: 1;
		min-width: 200px;
	}
	.editor-pane > .error {
		margin: 12px 20px 0;
	}
	textarea {
		flex: 1;
		min-height: 0;
		resize: none;
		border: 0;
		outline: none;
		background: none;
		color: var(--text);
		font: 400 15px/1.7 var(--font);
		padding: 18px 20px 40px;
		tab-size: 4;
	}
	.markdown {
		flex: 1;
		min-height: 0;
		overflow-y: auto;
		padding: 18px 24px 40px;
		font-size: 15px;
		line-height: 1.7;
		color: var(--text-2);
		user-select: text;
	}
	.markdown :global(:is(h1, h2, h3, h4)) {
		color: var(--text);
		margin: 1.2em 0 0.5em;
		line-height: 1.3;
	}
	.markdown :global(h1) {
		font-size: 24px;
	}
	.markdown :global(h2) {
		font-size: 19px;
	}
	.markdown :global(h3) {
		font-size: 16px;
	}
	.markdown :global(:first-child) {
		margin-top: 0;
	}
	.markdown :global(p),
	.markdown :global(ul),
	.markdown :global(ol),
	.markdown :global(blockquote),
	.markdown :global(pre),
	.markdown :global(table) {
		margin: 0 0 0.9em;
	}
	.markdown :global(img) {
		max-width: 100%;
		border-radius: var(--radius);
	}
	.markdown :global(code) {
		font: 13px var(--mono);
		background: #1a1e24;
		border-radius: 4px;
		padding: 1px 5px;
	}
	.markdown :global(pre) {
		background: #1a1e24;
		border-radius: var(--radius);
		padding: 12px 14px;
		overflow-x: auto;
	}
	.markdown :global(pre code) {
		padding: 0;
		background: none;
	}
	.markdown :global(blockquote) {
		border-left: 3px solid var(--line-hover);
		padding-left: 14px;
		color: var(--muted);
	}
	.markdown :global(hr) {
		border: 0;
		border-top: 1px solid var(--line-strong);
		margin: 1.5em 0;
	}
	.markdown :global(table) {
		border-collapse: collapse;
	}
	.markdown :global(:is(th, td)) {
		border: 1px solid var(--line-strong);
		padding: 6px 10px;
	}
	.placeholder {
		margin: auto;
		display: flex;
		flex-direction: column;
		align-items: center;
		gap: 10px;
	}
	.muted {
		color: var(--muted);
	}
	.toast {
		position: fixed;
		left: 50%;
		bottom: 24px;
		transform: translateX(-50%);
		display: flex;
		align-items: center;
		gap: 12px;
		padding: 8px 8px 8px 16px;
		border-radius: var(--radius);
		background: var(--raised);
		border: 1px solid var(--line-strong);
		box-shadow: 0 8px 24px rgb(0 0 0 / 0.4);
		font-size: 13px;
		z-index: 20;
	}

	@media (max-width: 1180px) {
		.notes {
			grid-template-columns: minmax(240px, 300px) minmax(0, 1fr);
		}
		.filters {
			display: none;
		}
		.new-label {
			display: none;
		}
	}
	@media (max-width: 760px) {
		.notes {
			grid-template-columns: 1fr;
			height: calc(100vh - 140px);
		}
		.notes.has-note .list-pane,
		.notes:not(.has-note) .editor-pane {
			display: none;
		}
		.list-pane {
			border-right: 0;
		}
		.back {
			display: inline-flex;
		}
	}
</style>
