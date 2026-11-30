<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import {
		api,
		ApiError,
		errorMessage,
		formatBytes,
		formatDate,
		getLocale,
		Icon,
		LanguageSelect,
		Logo,
		m,
		PasswordInput,
		type PublicNode,
		type PublicShareInfo
	} from '#lib';

	// Public page for a share link: no login. Password links are unlocked once
	// per browser tab (the access token lives in sessionStorage).
	const token = $derived(page.params.token ?? '');
	const path = $derived(page.url.searchParams.get('path') || '/');
	const storageKey = $derived(`kk-share-${token}`);

	let info = $state<PublicShareInfo | null>(null);
	let access = $state('');
	let folder = $state<PublicNode | null>(null);
	let children = $state<PublicNode[]>([]);
	let error = $state('');
	let gone = $state(false);
	let password = $state('');
	let unlocking = $state(false);

	async function load() {
		error = '';
		try {
			access = sessionStorage.getItem(storageKey) ?? '';
			info = await api.publicShare.info(token, access);
			if (info.password_required && !info.item) {
				access = '';
				return;
			}
			if (info.item?.kind === 'dir') {
				const r = await api.publicShare.children(token, path, access);
				folder = r.folder;
				children = r.children;
			}
		} catch (err) {
			if (err instanceof ApiError && (err.code === 'not_found' || err.code === 'share_expired')) gone = true;
			error = errorMessage(err);
		}
	}

	$effect(() => {
		void path; // reload when browsing into a subfolder
		load();
	});

	async function unlock(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		unlocking = true;
		try {
			const r = await api.publicShare.unlock(token, password);
			sessionStorage.setItem(storageKey, r.access_token);
			password = '';
			await load();
		} catch (err) {
			error = errorMessage(err);
		} finally {
			unlocking = false;
		}
	}

	const sorted = $derived.by(() => {
		const collator = new Intl.Collator(getLocale(), { numeric: true, sensitivity: 'base' });
		return [...children].sort(
			(a, b) => (a.kind === b.kind ? 0 : a.kind === 'dir' ? -1 : 1) || collator.compare(a.name, b.name)
		);
	});

	const crumbs = $derived.by(() => {
		const out = [{ name: info?.item?.name ?? '', path: '/' }];
		const parts = path.split('/').filter(Boolean);
		parts.forEach((name, i) => out.push({ name, path: '/' + parts.slice(0, i + 1).join('/') }));
		return out;
	});

	const open = (p: string) => goto(`?path=${encodeURIComponent(p)}`);
	const download = (p: string) => api.publicShare.contentUrl(token, p, access);
	const modified = (n: PublicNode) => formatDate(new Date(n.mtime_ms).toISOString());
</script>

<svelte:head>
	<title>{info?.item?.name ?? m.public_share_title()} · KumoKeep</title>
	<meta name="robots" content="noindex, nofollow" />
</svelte:head>

<main class="public">
	<header class="top">
		<Logo /><span class="brand">KumoKeep</span>
	</header>

	<div class="card">
		{#if gone}
			<div class="state">
				<Icon name="link" size={28} />
				<h1>{m.public_share_unavailable_title()}</h1>
				<p>{error}</p>
			</div>
		{:else if !info}
			<p class="muted">{error || m.common_loading()}</p>
		{:else if info.password_required && !info.item}
			<form class="unlock" onsubmit={unlock}>
				<Icon name="lock" size={28} />
				<h1>{m.public_share_locked_title()}</h1>
				<p class="muted">{m.public_share_locked_text()}</p>
				<PasswordInput id="share-password" bind:value={password} autocomplete="off" required />
				{#if error}<p class="error" role="alert">{error}</p>{/if}
				<button type="submit" class="btn btn-primary btn-block" disabled={unlocking || !password}>
					{m.public_share_unlock()}
				</button>
			</form>
		{:else if info.item?.kind === 'file'}
			<div class="state">
				<Icon name="file" size={32} />
				<h1 class="filename">{info.item.name}</h1>
				<p class="muted">{formatBytes(info.item.size)} · {modified(info.item)}</p>
				<a class="btn btn-primary btn-lg" href={download('/')} download={info.item.name}>
					<Icon name="download" />{m.files_download()}
				</a>
			</div>
		{:else if info.item}
			<nav class="crumbs" aria-label={m.files_breadcrumb_label()}>
				{#each crumbs as c, i (c.path)}
					{#if i > 0}<Icon name="chevronRight" size={16} />{/if}
					{#if i === crumbs.length - 1}
						<span class="current" aria-current="page">{c.name}</span>
					{:else}
						<a href="?path={encodeURIComponent(c.path)}">{c.name}</a>
					{/if}
				{/each}
			</nav>
			{#if error}<p class="error" role="alert">{error}</p>{/if}
			{#if sorted.length === 0}
				<p class="muted empty">{m.public_share_empty_folder()}</p>
			{:else}
				<ul class="list">
					{#each sorted as n (n.path)}
						<li>
							{#if n.kind === 'dir'}
								<button type="button" class="name" onclick={() => open(n.path)}>
									<Icon name="folder" class="dir" />{n.name}
								</button>
								<span class="meta"></span>
							{:else}
								<a class="name" href={download(n.path)} download={n.name}><Icon name="file" />{n.name}</a>
								<span class="meta">{formatBytes(n.size)}</span>
								<a class="icon-btn" href={download(n.path)} download={n.name} aria-label="{m.files_download()}: {n.name}" title={m.files_download()}>
									<Icon name="download" />
								</a>
							{/if}
						</li>
					{/each}
				</ul>
			{/if}
			{#if folder && info.expires_at}
				<p class="muted small">{m.public_share_expires({ date: formatDate(info.expires_at) })}</p>
			{/if}
		{/if}
	</div>

	<footer><LanguageSelect /></footer>
</main>

<style>
	.public {
		min-height: 100vh;
		padding: 32px 20px;
		display: flex;
		flex-direction: column;
		align-items: center;
		gap: 24px;
	}
	.top {
		display: flex;
		align-items: center;
		gap: 10px;
		font-weight: 700;
	}
	.card {
		width: 100%;
		max-width: 640px;
		padding: 24px;
		border-radius: 16px;
		background: var(--surface);
		border: 1px solid var(--line);
	}
	.state,
	.unlock {
		display: flex;
		flex-direction: column;
		align-items: center;
		gap: 12px;
		text-align: center;
		color: var(--text-2);
	}
	.unlock {
		align-items: stretch;
		max-width: 340px;
		margin: 0 auto;
	}
	.unlock > :global(svg) {
		align-self: center;
	}
	h1 {
		font-size: 20px;
		font-weight: 700;
		color: var(--text);
	}
	.filename {
		word-break: break-word;
	}
	.muted {
		color: var(--muted);
	}
	.small {
		font-size: 12px;
		margin-top: 12px;
	}
	.empty {
		padding: 24px;
		text-align: center;
	}
	.crumbs {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 4px;
		margin-bottom: 12px;
		font-weight: 700;
		font-size: 17px;
	}
	.crumbs a {
		color: var(--muted);
		text-decoration: none;
	}
	.crumbs a:hover {
		color: var(--text);
	}
	.list {
		list-style: none;
		margin: 0;
		padding: 0;
	}
	li {
		display: flex;
		align-items: center;
		gap: 12px;
		min-height: 44px;
		border-top: 1px solid var(--line);
	}
	.name {
		flex: 1;
		min-width: 0;
		display: inline-flex;
		align-items: center;
		gap: 10px;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
		color: var(--text);
		text-decoration: none;
		background: none;
		border: 0;
		padding: 0;
		font: inherit;
		cursor: pointer;
		text-align: left;
	}
	.name:hover {
		color: var(--link-hover);
	}
	.name :global(.dir) {
		color: var(--accent);
	}
	.meta {
		font-size: 13px;
		color: var(--muted);
	}
</style>
