<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { api, ApiError, AuthShell, errorMessage, getLocale, m, PasswordInput } from '#lib';

	// Invite links look like /register?invite=<token> (see POST /admin/invites).
	const invite = page.url.searchParams.get('invite') ?? '';

	let username = $state('');
	let email = $state('');
	let password = $state('');
	let error = $state('');
	let errorField = $state('');
	let submitting = $state(false);

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		errorField = '';
		submitting = true;
		try {
			// The account starts in the language this page is shown in.
			await api.register(invite, username, email, password, getLocale());
			await goto('/');
		} catch (err) {
			error = errorMessage(err);
			errorField = err instanceof ApiError ? (err.field ?? '') : '';
		} finally {
			submitting = false;
		}
	}
</script>

<svelte:head>
	<title>{m.register_title()} · KumoKeep</title>
</svelte:head>

<AuthShell title={m.register_title()} subtitle={m.login_subtitle()}>
	{#if !invite}
		<p class="missing">{m.register_missing_invite()}</p>
	{:else}
		<form class="auth-form" onsubmit={submit}>
			<div class="field">
				<label class="field-label" for="username">{m.register_username_label()}</label>
				<input
					id="username"
					class="input"
					bind:value={username}
					autocomplete="username"
					autocapitalize="none"
					required
					aria-invalid={errorField === 'username'}
					aria-describedby="username-hint"
				/>
				<span class="hint" id="username-hint">{m.register_username_hint({ min: 3, max: 32 })}</span>
			</div>
			<div class="field">
				<label class="field-label" for="email">{m.register_email_label()}</label>
				<input
					id="email"
					class="input"
					type="email"
					bind:value={email}
					autocomplete="email"
					required
					aria-invalid={errorField === 'email'}
				/>
			</div>
			<div class="field">
				<label class="field-label" for="password">{m.register_password_label()}</label>
				<PasswordInput
					id="password"
					bind:value={password}
					autocomplete="new-password"
					required
					aria-invalid={errorField === 'password'}
					aria-describedby="password-hint"
				/>
				<span class="hint" id="password-hint">{m.register_password_hint({ min: 12 })}</span>
			</div>
			{#if error}<p class="error" role="alert">{error}</p>{/if}
			<button type="submit" class="btn btn-primary btn-lg btn-block" disabled={submitting}>
				{m.register_submit()}
			</button>
		</form>
	{/if}

	{#snippet after()}
		{m.register_have_account()} <a href="/">{m.login_title()}</a>
	{/snippet}
</AuthShell>

<style>
	.auth-form {
		display: flex;
		flex-direction: column;
		gap: 18px;
	}
	.missing {
		color: var(--text-2);
		line-height: 1.6;
	}
</style>
