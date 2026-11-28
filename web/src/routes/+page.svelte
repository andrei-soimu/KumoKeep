<script lang="ts">
	import { api, errorMessage, followUserLocale, LanguageSelect, m, type User } from '#lib';

	let user = $state<User | null>(null);
	let loading = $state(true);
	let login = $state('');
	let password = $state('');
	let error = $state('');

	$effect(() => {
		api
			.me()
			.then((u) => {
				user = u;
				followUserLocale(u);
			})
			.catch(() => (user = null))
			.finally(() => (loading = false));
	});

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		try {
			const u = await api.login(login, password);
			password = '';
			user = u;
			followUserLocale(u);
		} catch (err) {
			error = errorMessage(err);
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

<main>
	<h1>KumoKeep</h1>

	{#if loading}
		<p>{m.common_loading()}</p>
	{:else if user}
		<p>{m.home_signed_in_as({ username: user.username })}</p>
		<p>{user.role === 'admin' ? m.home_role_admin() : m.home_role_user()}</p>
		<button onclick={logout}>{m.logout_button()}</button>
	{:else}
		<h2>{m.login_title()}</h2>
		<form onsubmit={submit}>
			<label>
				{m.login_username_label()}
				<input bind:value={login} autocomplete="username" required />
			</label>
			<label>
				{m.login_password_label()}
				<input type="password" bind:value={password} autocomplete="current-password" required />
			</label>
			{#if error}<p class="error" role="alert">{error}</p>{/if}
			<button type="submit">{m.login_submit()}</button>
		</form>
	{/if}

	{#if !loading}
		<footer><LanguageSelect {user} /></footer>
	{/if}
</main>
