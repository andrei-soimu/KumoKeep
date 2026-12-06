<script lang="ts">
	import { getContext } from 'svelte';
	import { ActivityList, api, Icon, m, type ActivityCategory, type User } from '#lib';

	// Everyone's security events, for administrators.
	const session = getContext<{ readonly user: User | null } | undefined>('session');
	const admin = $derived(session?.user?.role === 'admin');

	let typed = $state('');
	let user = $state('');
	const load = $derived((q: { category: ActivityCategory | ''; before?: number }) =>
		api.adminActivity({ ...q, user })
	);

	function apply(e: SubmitEvent) {
		e.preventDefault();
		user = typed.trim();
	}
	function pick(name: string) {
		typed = user = name;
	}
	function clear() {
		typed = user = '';
	}
</script>

<svelte:head>
	<title>{m.activity_title()} · KumoKeep</title>
</svelte:head>

<section class="page">
	<header>
		<h1>{m.activity_title()}</h1>
		<p>{m.activity_intro()}</p>
	</header>

	{#if !admin}
		<p class="error" role="alert">{m.error_forbidden()}</p>
	{:else}
		<form class="user-filter" onsubmit={apply}>
			<label class="field-label" for="activity-user">{m.activity_user_label()}</label>
			<input
				id="activity-user"
				class="input"
				bind:value={typed}
				placeholder={m.activity_user_placeholder()}
				autocomplete="off"
				spellcheck="false"
			/>
			<button type="submit" class="btn">{m.activity_user_apply()}</button>
			{#if user}
				<button type="button" class="btn btn-ghost" onclick={clear}>
					<Icon name="close" size={16} />{m.activity_user_clear()}
				</button>
			{/if}
		</form>
		<ActivityList {load} showUser onuser={pick} />
	{/if}
</section>

<style>
	.page {
		max-width: 860px;
		display: flex;
		flex-direction: column;
		gap: 20px;
	}
	header {
		display: flex;
		flex-direction: column;
		gap: 6px;
	}
	h1 {
		font-size: 24px;
		font-weight: 700;
		letter-spacing: -0.02em;
	}
	header p {
		color: var(--muted);
	}
	.user-filter {
		display: flex;
		align-items: center;
		gap: 10px;
		flex-wrap: wrap;
	}
	.user-filter .input {
		width: auto;
		flex: 0 1 240px;
	}
</style>
