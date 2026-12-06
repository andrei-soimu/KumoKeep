<script lang="ts">
	import { Icon, m } from '#lib';

	// New recovery codes, shown once: only their hashes stay on the server.
	let { codes, ondone }: { codes: string[]; ondone: () => void } = $props();

	let copied = $state(false);
	const text = $derived(codes.join('\n') + '\n');

	async function copy() {
		await navigator.clipboard.writeText(text);
		copied = true;
		setTimeout(() => (copied = false), 2000);
	}

	function download() {
		const url = URL.createObjectURL(new Blob([m.security_codes_file_header() + '\n\n' + text], { type: 'text/plain' }));
		const a = Object.assign(document.createElement('a'), { href: url, download: 'kumokeep-recovery-codes.txt' });
		a.click();
		URL.revokeObjectURL(url);
	}
</script>

<div class="card codes-card" role="region" aria-labelledby="codes-title">
	<h2 id="codes-title"><Icon name="shield" size={18} />{m.security_codes_new_title()}</h2>
	<p>{m.security_codes_new_text()}</p>
	<ul class="codes selectable">
		{#each codes as c (c)}<li><code>{c}</code></li>{/each}
	</ul>
	<div class="actions">
		<button type="button" class="btn" onclick={copy}>
			<Icon name={copied ? 'check' : 'copy'} size={16} />{copied ? m.security_copied() : m.security_copy()}
		</button>
		<button type="button" class="btn" onclick={download}>
			<Icon name="download" size={16} />{m.security_codes_download()}
		</button>
		<button type="button" class="btn btn-primary" onclick={ondone}>{m.security_codes_saved()}</button>
	</div>
</div>

<style>
	.codes-card {
		border-color: var(--accent);
	}
	h2 {
		display: flex;
		align-items: center;
		gap: 8px;
		font-size: 16px;
	}
	.codes {
		list-style: none;
		margin: 0;
		padding: 0;
		display: grid;
		grid-template-columns: repeat(auto-fill, minmax(150px, 1fr));
		gap: 8px;
	}
	code {
		display: block;
		font: 500 15px var(--mono);
		letter-spacing: 0.04em;
		padding: 8px 10px;
		border-radius: var(--radius);
		background: #1a1e24;
		border: 1px solid var(--line-strong);
		text-align: center;
	}
	.actions {
		display: flex;
		gap: 8px;
		flex-wrap: wrap;
	}
</style>
