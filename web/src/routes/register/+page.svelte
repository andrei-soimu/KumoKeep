<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { api, ApiError, errorMessage, getLocale, LanguageSelect, m } from '#lib';

	// Invite links look like /register?invite=<token> (see POST /admin/invites).
	const invite = page.url.searchParams.get('invite') ?? '';

	let username = $state('');
	let email = $state('');
	let password = $state('');
	let error = $state('');
	let errorField = $state('');

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		errorField = '';
		try {
			// The account starts in the language this page is shown in.
			await api.register(invite, username, email, password, getLocale());
			await goto('/');
		} catch (err) {
			error = errorMessage(err);
			errorField = err instanceof ApiError ? (err.field ?? '') : '';
		}
	}
</script>

<svelte:head>
	<title>{m.register_title()} · KumoKeep</title>
</svelte:head>

<main>
	<h1>KumoKeep</h1>
	<h2>{m.register_title()}</h2>

	{#if !invite}
		<p>{m.register_missing_invite()}</p>
	{:else}
		<form onsubmit={submit}>
			<label>
				{m.register_username_label()}
				<input
					bind:value={username}
					autocomplete="username"
					autocapitalize="none"
					required
					aria-invalid={errorField === 'username'}
				/>
				<span class="hint">{m.register_username_hint({ min: 3, max: 32 })}</span>
			</label>
			<label>
				{m.register_email_label()}
				<input
					type="email"
					bind:value={email}
					autocomplete="email"
					required
					aria-invalid={errorField === 'email'}
				/>
			</label>
			<label>
				{m.register_password_label()}
				<input
					type="password"
					bind:value={password}
					autocomplete="new-password"
					required
					aria-invalid={errorField === 'password'}
				/>
				<span class="hint">{m.register_password_hint({ min: 12 })}</span>
			</label>
			{#if error}<p class="error" role="alert">{error}</p>{/if}
			<button type="submit">{m.register_submit()}</button>
		</form>
	{/if}

	<p><a href="/">{m.register_have_account()} {m.login_title()}</a></p>

	<footer><LanguageSelect /></footer>
</main>
