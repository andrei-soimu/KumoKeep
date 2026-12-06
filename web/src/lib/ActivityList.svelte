<script lang="ts">
	import { describeAgent, describeEvent, activityCategories } from './activity';
	import type { ActivityCategory, ActivityEvent, ActivityPage } from './api';
	import Icon from './Icon.svelte';
	import { errorMessage, formatDateTime, formatRelative } from './i18n';
	import { m } from './paraglide/messages.js';

	// A filterable, paged list of audit-log events. `load` fetches one page;
	// a new `load` (another user filter, say) starts over.
	let {
		load,
		showUser = false,
		onuser
	}: {
		load: (q: { category: ActivityCategory | ''; before?: number }) => Promise<ActivityPage>;
		/** Administrators' list: say whose event it was. */
		showUser?: boolean;
		/** Clicking a username (administrators' list). */
		onuser?: (username: string) => void;
	} = $props();

	let category = $state<ActivityCategory | ''>('');
	let events = $state<ActivityEvent[]>([]);
	let next = $state<number | null>(null);
	let loading = $state(true);
	let error = $state('');
	let generation = 0;

	async function fetchPage(more: boolean) {
		const gen = more ? generation : ++generation;
		loading = true;
		error = '';
		try {
			const page = await load({ category, before: more ? (next ?? undefined) : undefined });
			if (gen !== generation) return; // a newer filter won
			events = more ? [...events, ...page.events] : page.events;
			next = page.next;
		} catch (err) {
			if (gen !== generation) return;
			error = errorMessage(err);
			if (!more) events = [];
		} finally {
			if (gen === generation) loading = false;
		}
	}

	$effect(() => {
		// Re-runs when load or the category changes.
		void load;
		void category;
		fetchPage(false);
	});
</script>

<div class="activity">
	<div class="filters">
		<label class="field-label" for="activity-category">{m.activity_filter_label()}</label>
		<select id="activity-category" class="select" bind:value={category}>
			<option value="">{m.activity_cat_all()}</option>
			{#each activityCategories as c (c.value)}
				<option value={c.value}>{c.label()}</option>
			{/each}
		</select>
	</div>

	{#if error}<p class="error" role="alert">{error}</p>{/if}

	{#if events.length}
		<ul class="list">
			{#each events as e (e.id)}
				{@const d = describeEvent(e)}
				{@const agent = describeAgent(e.user_agent)}
				<li class="row" class:problem={d.problem}>
					<span class="row-icon"><Icon name={d.icon} size={16} /></span>
					<div class="info">
						<span class="what">
							{#if showUser}
								{#if e.user}
									{#if onuser}
										<button type="button" class="who" onclick={() => onuser(e.user!.username)}>{e.user.username || m.activity_deleted_user()}</button>
									{:else}
										<span class="who">{e.user.username || m.activity_deleted_user()}</span>
									{/if}
								{:else}
									<span class="who none">{m.activity_no_user()}</span>
								{/if}
							{/if}
							{d.text}
						</span>
						<span class="meta">
							<time datetime={e.created_at} title={formatDateTime(e.created_at)}>{formatRelative(e.created_at)}</time>
							{#if agent}· {agent}{/if}
							{#if e.ip}· <span title={e.user_agent}>{e.ip === 'cli' ? m.activity_cli() : e.ip}</span>{/if}
						</span>
					</div>
				</li>
			{/each}
		</ul>
	{:else if !loading && !error}
		<p class="muted">{category ? m.activity_none_filtered() : m.activity_none()}</p>
	{/if}

	{#if loading}
		<p class="muted" role="status">{m.common_loading()}</p>
	{:else if next !== null}
		<div><button type="button" class="btn" onclick={() => fetchPage(true)}>{m.activity_more()}</button></div>
	{/if}
</div>

<style>
	.activity {
		display: flex;
		flex-direction: column;
		gap: 12px;
	}
	.filters {
		display: flex;
		align-items: center;
		gap: 10px;
		flex-wrap: wrap;
	}
	.filters .select {
		width: auto;
		min-width: 200px;
	}
	.list {
		list-style: none;
		margin: 0;
		padding: 0;
		border: 1px solid var(--line);
		border-radius: var(--radius);
	}
	.row {
		display: flex;
		align-items: flex-start;
		gap: 10px;
		padding: 10px 12px;
	}
	.row + .row {
		border-top: 1px solid var(--line);
	}
	.row-icon {
		flex: none;
		display: flex;
		margin-top: 2px;
		color: var(--muted);
	}
	.problem .row-icon {
		color: var(--danger);
	}
	.info {
		flex: 1;
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: 2px;
	}
	.what {
		overflow-wrap: anywhere;
	}
	.who {
		font: inherit;
		font-weight: 600;
		margin-right: 4px;
		padding: 0;
		border: 0;
		background: none;
		color: var(--text);
	}
	button.who {
		cursor: pointer;
		color: var(--link);
	}
	button.who:hover {
		color: var(--link-hover);
		text-decoration: underline;
	}
	.who.none {
		font-weight: 500;
		color: var(--muted);
	}
	.meta {
		font-size: 13px;
		color: var(--muted);
	}
	.muted {
		color: var(--muted);
	}
</style>
