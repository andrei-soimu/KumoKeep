<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import {
		api,
		AppShell,
		AuthShell,
		errorMessage,
		followUserLocale,
		m,
		PasswordInput,
		safeNext,
		type User
	} from '#lib';

	// Pages that need a session send people here with ?next=/where/they/were.
	const next = page.url.searchParams.get('next');
	const continueTo = () => {
		if (next) goto(safeNext(next), { replaceState: true });
	};

	let user = $state<User | null>(null);
	let loading = $state(true);
	let login = $state('');
	let password = $state('');
	let error = $state('');
	let submitting = $state(false);

	$effect(() => {
		api
			.me()
			.then((u) => {
				user = u;
				followUserLocale(u);
				continueTo();
			})
			.catch(() => (user = null))
			.finally(() => (loading = false));
	});

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		submitting = true;
		try {
			const u = await api.login(login, password);
			password = '';
			user = u;
			followUserLocale(u);
			continueTo();
		} catch (err) {
			error = errorMessage(err);
		} finally {
			submitting = false;
		}
	}

	async function logout() {
		await api.logout();
		user = null;
	}
</script>

<svelte:head>
	<title>KumoKeep</title>
</svelte:head>

{#if loading}
	<p class="loading" aria-live="polite">{m.common_loading()}</p>
{:else if user}
	<AppShell {user} onlogout={logout}>
		<section class="home">
			<h1>{m.home_welcome({ username: user.username })}</h1>
			<p>{m.home_intro()}</p>
		</section>
	</AppShell>
{:else}
	<AuthShell title={m.login_title_long()} subtitle={m.login_subtitle()}>
		<form class="auth-form" onsubmit={submit}>
			<div class="field">
				<label class="field-label" for="login">{m.login_username_label()}</label>
				<input
					id="login"
					class="input"
					bind:value={login}
					autocomplete="username"
					autocapitalize="none"
					required
				/>
			</div>
			<div class="field">
				<label class="field-label" for="password">{m.login_password_label()}</label>
				<PasswordInput
					id="password"
					bind:value={password}
					autocomplete="current-password"
					required
				/>
			</div>
			{#if error}<p class="error" role="alert">{error}</p>{/if}
			<button type="submit" class="btn btn-primary btn-lg btn-block" disabled={submitting}>
				{m.login_submit()}
			</button>
			<p class="note">{m.login_invite_note()}</p>
		</form>
	</AuthShell>
{/if}

<style>
	.loading {
		min-height: 100vh;
		display: flex;
		align-items: center;
		justify-content: center;
		color: var(--muted);
	}
	.home {
		max-width: 640px;
		display: flex;
		flex-direction: column;
		gap: 8px;
	}
	.home h1 {
		font-size: 24px;
		font-weight: 700;
		letter-spacing: -0.02em;
	}
	.home p {
		color: var(--muted);
	}
	.auth-form {
		display: flex;
		flex-direction: column;
		gap: 18px;
	}
	.note {
		font-size: 12px;
		color: var(--muted);
		text-align: center;
	}
</style>
