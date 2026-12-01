<script lang="ts">
	import Icon from '$web/lib/Icon.svelte';
	import { m } from '../paraglide/messages.js';
	import { app, errorInfo, type Pair, type Status } from './api';
	import { ago, errorText, tildify } from './format';
	import AddFolder from './AddFolder.svelte';

	let { status, now }: { status: Status; now: number } = $props();

	let adding = $state(false);
	let confirmRemove = $state('');
	let busy = $state(false);
	let error = $state('');
	let notes = $state<string[]>([]);

	async function act(f: () => Promise<unknown>) {
		busy = true;
		error = '';
		try {
			await f();
		} catch (e) {
			error = errorText(errorInfo(e));
		} finally {
			busy = false;
		}
	}

	async function useDefaults() {
		await act(async () => {
			const res = await app.addDefaults();
			notes = (res.skipped ?? []).map((s) =>
				m.folders_skipped({ folder: tildify(s.local), reason: errorText(s.error) })
			);
		});
	}

	function iconFor(p: Pair) {
		if (p.remote === '/Notes') return 'note' as const;
		if (p.remote === '/Photos') return 'photo' as const;
		return 'folder' as const;
	}

	function statusLine(p: Pair): string {
		if (status.state === 'syncing') return m.pair_syncing();
		if (!p.last_sync) return m.pair_never();
		return m.pair_synced({ when: ago(p.last_sync, now) });
	}
</script>

<div class="stack">
	{#if error}<p class="error" role="alert">{error}</p>{/if}
	{#each notes as note (note)}<p class="notice">{note}</p>{/each}

	{#if status.pairs.length === 0 && !adding}
		<div class="card stack empty">
			<h2>{m.folders_empty_title()}</h2>
			<p class="muted">{m.folders_empty_body()}</p>
			<div class="stack-tight">
				<button class="btn btn-primary btn-lg" disabled={busy} onclick={useDefaults}>
					{m.folders_defaults()}
				</button>
				<span class="hint">{m.folders_defaults_hint()}</span>
			</div>
			<button class="btn" onclick={() => (adding = true)}>
				<Icon name="folderPlus" size={16} />{m.folders_add()}
			</button>
		</div>
	{/if}

	{#each status.pairs as p (p.id)}
		{@const held = (p.held_local ?? 0) + (p.held_remote ?? 0)}
		<article class="card pair">
			<div class="pair-head">
				<span class="pair-icon"><Icon name={iconFor(p)} /></span>
				<div class="names">
					<strong class="selectable">{tildify(p.local)}</strong>
					<span class="muted selectable">↔ {p.remote}</span>
				</div>
				<button class="icon-btn" title={m.pair_open()} aria-label={m.pair_open()} onclick={() => app.open(p.local)}>
					<Icon name="external" />
				</button>
				<button
					class="icon-btn"
					title={m.pair_remove()}
					aria-label={m.pair_remove()}
					onclick={() => (confirmRemove = confirmRemove === p.id ? '' : p.id)}
				>
					<Icon name="close" />
				</button>
			</div>

			{#if held}
				<div class="notice warn block">
					<strong>{m.pair_held_title()}</strong>
					<span>
						{#if !p.held_local}
							{m.pair_held_remote({ count: p.held_remote ?? 0 })}
						{:else if !p.held_remote}
							{m.pair_held_local({ count: p.held_local })}
						{:else}
							{m.pair_held_both({ local: p.held_local, remote: p.held_remote })}
						{/if}
					</span>
					<div class="row">
						<button class="btn" disabled={busy} onclick={() => act(() => app.allowDeletes(p.id))}>
							{m.pair_held_allow()}
						</button>
						<button class="btn btn-ghost" onclick={() => app.open(p.local)}>{m.pair_open()}</button>
					</div>
				</div>
			{:else if p.error}
				<p class="notice warn"><Icon name="alert" size={16} /><span class="selectable">{errorText(p.error)}</span></p>
			{:else}
				<p class="muted line">{statusLine(p)}</p>
			{/if}

			{#if p.conflicts.length}
				<details class="conflicts">
					<summary>{m.pair_conflicts({ count: p.conflicts.length })}</summary>
					<p class="hint">{m.pair_conflicts_body()}</p>
					<ul>
						{#each p.conflicts as c (c)}
							<li>
								<span class="selectable" title={c}>{c.slice(p.local.length + 1)}</span>
								<button class="btn btn-ghost" onclick={() => app.showInFolder(c)}>{m.conflict_show()}</button>
							</li>
						{/each}
					</ul>
				</details>
			{/if}

			{#if confirmRemove === p.id}
				<div class="notice block">
					<span>{m.pair_remove_confirm()}</span>
					<div class="row">
						<button
							class="btn"
							disabled={busy}
							onclick={() => act(async () => {
								await app.removePair(p.id);
								confirmRemove = '';
							})}
						>
							{m.pair_remove()}
						</button>
						<button class="btn btn-ghost" onclick={() => (confirmRemove = '')}>{m.common_cancel()}</button>
					</div>
				</div>
			{/if}
		</article>
	{/each}

	{#if adding}
		<AddFolder onclose={() => (adding = false)} />
	{:else if status.pairs.length > 0}
		<div>
			<button class="btn" onclick={() => (adding = true)}>
				<Icon name="folderPlus" size={16} />{m.folders_add()}
			</button>
		</div>
	{/if}
</div>

<style>
	h2 {
		font-size: 17px;
	}
	.empty {
		align-items: flex-start;
	}
	.stack-tight {
		display: flex;
		flex-direction: column;
		gap: 6px;
	}
	.pair {
		display: flex;
		flex-direction: column;
		gap: 12px;
		padding: 16px;
	}
	.pair-head {
		display: flex;
		align-items: center;
		gap: 12px;
	}
	.pair-icon {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 36px;
		height: 36px;
		border-radius: var(--radius);
		background: var(--selected);
		color: var(--accent);
	}
	.names {
		flex: 1;
		min-width: 0;
		display: flex;
		flex-direction: column;
		line-height: 1.35;
	}
	.names > * {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.names span {
		font-size: 12px;
	}
	.line {
		font-size: 13px;
	}
	.block {
		flex-direction: column;
	}
	.conflicts summary {
		cursor: pointer;
		color: #f2cf8a;
		font-size: 13px;
	}
	.conflicts .hint {
		margin: 8px 0;
	}
	.conflicts ul {
		margin: 0;
		padding: 0;
		list-style: none;
	}
	.conflicts li {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
		padding: 4px 0;
		border-top: 1px solid var(--line);
		font-size: 13px;
	}
	.conflicts li span {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
</style>
