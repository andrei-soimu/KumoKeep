<script lang="ts">
	import Icon, { type IconName } from '$web/lib/Icon.svelte';
	import { m } from '../paraglide/messages.js';
	import { app, type Activity, type Status } from './api';
	import { ago, basename, dirname, tildify } from './format';

	let { status, now }: { status: Status; now: number } = $props();

	const kinds: Record<string, { icon: IconName; text: () => string }> = {
		upload: { icon: 'upload', text: m.activity_upload },
		download: { icon: 'download', text: m.activity_download },
		'mkdir-remote': { icon: 'folderPlus', text: m.activity_mkdir_remote },
		'mkdir-local': { icon: 'folderPlus', text: m.activity_mkdir_local },
		conflict: { icon: 'alert', text: m.activity_conflict },
		'move-remote': { icon: 'edit', text: m.activity_move_remote },
		'move-local': { icon: 'edit', text: m.activity_move_local },
		'delete-remote': { icon: 'trash', text: m.activity_delete_remote },
		'delete-local': { icon: 'trash', text: m.activity_delete_local }
	};

	function describe(a: Activity) {
		const k = kinds[a.kind] ?? { icon: 'file' as IconName, text: () => a.kind };
		return { icon: a.error ? ('alert' as IconName) : k.icon, text: k.text() };
	}

	// Deleted items can't be shown; the rest open in the file manager.
	const showable = (a: Activity) => !a.error && !a.kind.startsWith('delete-');
</script>

{#if status.activity.length === 0}
	<p class="muted empty">{m.activity_empty()}</p>
{:else}
	<ul class="list">
		{#each status.activity as a, i (a.time + a.path + i)}
			{@const d = describe(a)}
			<li class:failed={!!a.error}>
				<span class="kind"><Icon name={d.icon} size={16} /></span>
				<div class="what">
					<span class="name selectable" title={a.path}>{basename(a.path)}</span>
					<span class="muted detail">
						{d.text}
						· {tildify(dirname(a.path))}
						{#if a.from}· {m.activity_from({ path: tildify(a.from) })}{/if}
					</span>
					{#if a.error}<span class="err selectable">{m.activity_failed({ error: a.error })}</span>{/if}
				</div>
				<span class="muted when">{ago(a.time, now)}</span>
				{#if showable(a)}
					<button class="icon-btn" title={m.conflict_show()} aria-label={m.conflict_show()} onclick={() => app.showInFolder(a.path)}>
						<Icon name="folder" size={16} />
					</button>
				{/if}
			</li>
		{/each}
	</ul>
{/if}

<style>
	.empty {
		padding: 24px 0;
		text-align: center;
	}
	.list {
		margin: 0;
		padding: 0;
		list-style: none;
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
		background: var(--surface);
	}
	li {
		display: flex;
		align-items: center;
		gap: 12px;
		padding: 8px 12px;
		border-top: 1px solid var(--line);
		min-height: 52px;
	}
	li:first-child {
		border-top: 0;
	}
	.kind {
		color: var(--muted);
		display: inline-flex;
	}
	.failed .kind {
		color: var(--danger);
	}
	.what {
		flex: 1;
		min-width: 0;
		display: flex;
		flex-direction: column;
		line-height: 1.35;
	}
	.what > * {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.detail,
	.when {
		font-size: 12px;
	}
	.when {
		white-space: nowrap;
	}
	.err {
		font-size: 12px;
		color: var(--danger);
	}
</style>
