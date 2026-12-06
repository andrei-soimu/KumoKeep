<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import {
		api,
		ApiError,
		AppShell,
		AuthShell,
		errorMessage,
		followUserLocale,
		getPasskey,
		Icon,
		m,
		passkeysSupported,
		PasswordInput,
		safeNext,
		type PendingSignIn,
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
	const canPasskey = passkeysSupported();

	// After the password, accounts with two-step sign-in finish here.
	let pending = $state<PendingSignIn | null>(null);
	let useRecovery = $state(false);
	let code = $state('');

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

	function signedIn(u: User) {
		password = code = '';
		pending = null;
		user = u;
		followUserLocale(u);
		continueTo();
	}

	async function run(fn: () => Promise<void>) {
		error = '';
		submitting = true;
		try {
			await fn();
		} catch (err) {
			// A closed passkey prompt isn't an error worth a message.
			if (!(err instanceof ApiError && err.code === 'passkey_cancelled')) error = errorMessage(err);
			if (err instanceof ApiError && err.code === 'login_expired') restart();
		} finally {
			submitting = false;
		}
	}

	const submit = (e: SubmitEvent) => {
		e.preventDefault();
		return run(async () => {
			const res = await api.login(login, password);
			if ('second_step' in res) {
				password = '';
				pending = res.second_step;
				useRecovery = !pending.methods.includes('totp') && !pending.methods.includes('passkey');
			} else {
				signedIn(res);
			}
		});
	};

	const submitCode = (e: SubmitEvent) => {
		e.preventDefault();
		if (!pending) return;
		const p = pending;
		return run(async () => signedIn(await api.loginSecondStep(p.token, useRecovery ? 'recovery_code' : 'totp', code)));
	};

	// With a pending sign-in, the passkey is its second step; without, it
	// signs in on its own.
	const passkey = () =>
		run(async () => {
			const c = await api.passkeyLoginOptions(pending?.token ?? '');
			signedIn(await api.passkeyLogin(c.token, await getPasskey(c.options)));
		});

	function restart() {
		pending = null;
		code = '';
		useRecovery = false;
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
	{#if pending}
		<AuthShell title={m.login_two_step_title()} subtitle={m.login_two_step_subtitle()}>
			<div class="auth-form">
				{#if pending.methods.includes('passkey') && !useRecovery}
					<button type="button" class="btn btn-primary btn-lg btn-block" disabled={submitting} onclick={passkey}>
						<Icon name="key" size={18} />{m.login_use_passkey()}
					</button>
				{/if}
				{#if pending.methods.includes('passkey') && pending.methods.includes('totp') && !useRecovery}
					<p class="or"><span>{m.login_or()}</span></p>
				{/if}
				{#if pending.methods.includes('totp') || useRecovery}
					<form class="auth-form" onsubmit={submitCode}>
						<div class="field">
							<label class="field-label" for="code">
								{useRecovery ? m.login_recovery_label() : m.login_code_label()}
							</label>
							{#if useRecovery}
								<input
									id="code"
									class="input code"
									bind:value={code}
									autocomplete="off"
									autocapitalize="none"
									spellcheck="false"
									placeholder="xxxxx-xxxxx"
									required
								/>
							{:else}
								<input
									id="code"
									class="input code"
									bind:value={code}
									inputmode="numeric"
									autocomplete="one-time-code"
									maxlength="7"
									required
								/>
							{/if}
						</div>
						{#if error}<p class="error" role="alert">{error}</p>{/if}
						<button
							type="submit"
							class="btn btn-lg btn-block"
							class:btn-primary={!pending.methods.includes('passkey') || useRecovery}
							disabled={submitting || code.trim() === ''}
						>
							{m.login_verify()}
						</button>
					</form>
				{:else if error}
					<p class="error" role="alert">{error}</p>
				{/if}
				<div class="links">
					{#if pending.methods.includes('recovery_code')}
						<button type="button" class="link-btn" onclick={() => ((useRecovery = !useRecovery), (code = ''), (error = ''))}>
							{useRecovery ? m.login_use_other_step() : m.login_use_recovery()}
						</button>
					{/if}
					<button type="button" class="link-btn" onclick={restart}>{m.login_start_over()}</button>
				</div>
			</div>
		</AuthShell>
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
				{#if canPasskey}
					<p class="or"><span>{m.login_or()}</span></p>
					<button type="button" class="btn btn-lg btn-block" disabled={submitting} onclick={passkey}>
						<Icon name="key" size={18} />{m.login_with_passkey()}
					</button>
				{/if}
				<p class="note">{m.login_invite_note()}</p>
			</form>
		</AuthShell>
	{/if}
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
	.or {
		display: flex;
		align-items: center;
		gap: 12px;
		font-size: 12px;
		color: var(--faint);
	}
	.or::before,
	.or::after {
		content: '';
		flex: 1;
		height: 1px;
		background: var(--line);
	}
	.code {
		font: 500 18px var(--mono);
		letter-spacing: 0.15em;
	}
	.links {
		display: flex;
		justify-content: space-between;
		gap: 12px;
		flex-wrap: wrap;
	}
	.link-btn {
		padding: 0;
		border: 0;
		background: none;
		color: var(--accent);
		font: inherit;
		font-size: 13px;
		cursor: pointer;
	}
	.link-btn:hover {
		text-decoration: underline;
	}
</style>
