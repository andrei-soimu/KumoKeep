<script lang="ts">
	import type { Share } from './api';
	import { formatDate, formatRelative } from './i18n';
	import Icon from './Icon.svelte';
	import { m } from './paraglide/messages.js';

	// One share link: the URL with a copy button, its settings, and Revoke.
	let { share, onrevoke, showPath = false }: { share: Share; onrevoke: () => void; showPath?: boolean } = $props();
	let copied = $state(false);

	async function copy() {
		try {
			await navigator.clipboard.writeText(share.url);
			copied = true;
			setTimeout(() => (copied = false), 2000);
		} catch {
			// Clipboard blocked: the URL is selectable.
		}
	}

	const folderHref = (path: string) =>
		'/files' + path.split('/').slice(0, -1).map(encodeURIComponent).join('/');
	const href = $derived(share.album_id ? `/photos?album=${encodeURIComponent(share.album_id)}` : folderHref(share.path));
	const label = $derived(share.album_id ? share.name : share.path);
	const expired = $derived(share.expires_at !== null && new Date(share.expires_at).getTime() <= Date.now());
</script>

<li class="row" class:unavailable={!share.available}>
	{#if showPath}
		<div class="what">
			<Icon name={share.kind === 'album' ? 'photo' : share.kind === 'dir' ? 'folder' : 'file'} />
			<a {href} class="path" title={label}>{label}</a>
		</div>
	{/if}
	<div class="url-line">
		<code title={share.url}>{share.url}</code>
		<button type="button" class="btn btn-ghost small" onclick={copy} disabled={!share.available}>
			<Icon name="copy" size={16} />{copied ? m.share_copied() : m.share_copy()}
		</button>
		<button type="button" class="btn btn-ghost small danger" onclick={onrevoke}>{m.share_revoke()}</button>
	</div>
	<div class="tags">
		{#if !share.available}
			<span class="tag warn">{expired ? m.share_tag_expired() : m.share_tag_in_trash()}</span>
		{/if}
		{#if share.has_password}<span class="tag"><Icon name="lock" size={12} />{m.share_tag_password()}</span>{/if}
		<span class="tag">
			{share.expires_at ? m.share_tag_expires({ date: formatDate(share.expires_at) }) : m.share_tag_no_expiry()}
		</span>
		<span class="tag">{m.share_tag_downloads({ count: share.downloads })}</span>
		{#if share.last_accessed_at}
			<span class="tag">{m.share_tag_last_opened({ when: formatRelative(share.last_accessed_at) })}</span>
		{/if}
	</div>
</li>

<style>
	.row {
		display: flex;
		flex-direction: column;
		gap: 8px;
		padding: 12px 14px;
	}
	.row + :global(.row) {
		border-top: 1px solid var(--line);
	}
	.unavailable code {
		color: var(--muted);
		text-decoration: line-through;
	}
	.what {
		display: flex;
		align-items: center;
		gap: 8px;
		min-width: 0;
		font-weight: 600;
	}
	.path {
		color: var(--text);
		text-decoration: none;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.path:hover {
		color: var(--link-hover);
	}
	.url-line {
		display: flex;
		align-items: center;
		gap: 6px;
		min-width: 0;
	}
	code {
		flex: 1;
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
		font: 500 12px var(--mono);
		color: var(--text-2);
	}
	.tags {
		display: flex;
		flex-wrap: wrap;
		gap: 6px;
	}
	.tag {
		display: inline-flex;
		align-items: center;
		gap: 4px;
		padding: 1px 8px;
		border-radius: 999px;
		background: var(--raised);
		border: 1px solid var(--line);
		color: var(--muted);
		font-size: 12px;
	}
	.tag.warn {
		color: var(--danger);
		border-color: var(--danger-bg);
		background: var(--danger-bg);
	}
	.btn.small {
		height: 28px;
		padding: 0 8px;
		font-size: 12px;
	}
	.danger:hover {
		color: var(--danger);
	}
</style>
