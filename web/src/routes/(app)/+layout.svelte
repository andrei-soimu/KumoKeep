<script lang="ts">
	import { setContext, type Snippet } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { api, ApiError, AppShell, errorMessage, followUserLocale, UploadPanel, type User } from '#lib';

	// Every page in (app) needs a signed-in user and the sidebar shell.
	// Signed-out visitors go to the login page and come back afterwards.
	let { children }: { children: Snippet } = $props();
	let user = $state<User | null>(null);
	let error = $state('');
	// Pages that change the user (two-step sign-in) update it here.
	setContext('session', {
		get user() {
			return user;
		}
	});

	$effect(() => {
		api
			.me()
			.then((u) => {
				user = u;
				followUserLocale(u);
			})
			.catch((err) => {
				if (err instanceof ApiError && err.status === 401) {
					goto(`/?next=${encodeURIComponent(page.url.pathname + page.url.search)}`, { replaceState: true });
				} else {
					error = errorMessage(err);
				}
			});
	});

	async function logout() {
		await api.logout();
		goto('/');
	}
</script>

{#if user}
	<AppShell {user} onlogout={logout}>{@render children()}</AppShell>
	<UploadPanel />
{:else if error}
	<p class="error page-error" role="alert">{error}</p>
{/if}

<style>
	.page-error {
		max-width: 480px;
		margin: 64px auto;
	}
</style>
