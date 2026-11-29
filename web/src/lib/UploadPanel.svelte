<script lang="ts">
	import { errorMessage, formatBytes } from './i18n';
	import Icon from './Icon.svelte';
	import { m } from './paraglide/messages.js';
	import { uploads, type UploadTask } from './uploads.svelte';

	// Floating list of uploads, shown on every signed-in page so uploads keep
	// going (and stay visible) while navigating.

	// Closing the tab would interrupt uploads; ask first.
	$effect(() => {
		const warn = (e: BeforeUnloadEvent) => {
			if (uploads.active) e.preventDefault();
		};
		window.addEventListener('beforeunload', warn);
		return () => window.removeEventListener('beforeunload', warn);
	});

	const percent = (t: UploadTask) => (t.size === 0 ? 100 : Math.floor((t.sent / t.size) * 100));

	function statusText(t: UploadTask): string {
		switch (t.status) {
			case 'queued':
				return m.uploads_status_queued();
			case 'uploading':
				return m.uploads_status_uploading({ sent: formatBytes(t.sent), size: formatBytes(t.size) });
			case 'done':
				return m.uploads_status_done();
			case 'cancelled':
				return m.uploads_status_cancelled();
			case 'conflict':
				return m.uploads_conflict();
			case 'error':
				return errorMessage(t.error);
		}
	}
</script>

{#if uploads.tasks.length > 0}
	<aside class="panel" aria-label={m.uploads_title()}>
		<header>
			<span>{m.uploads_title()}</span>
			<button type="button" class="btn btn-ghost small" onclick={() => uploads.clearFinished()}>
				{m.uploads_clear()}
			</button>
		</header>
		<ul>
			{#each uploads.tasks as t (t.id)}
				<li class={t.status}>
					<div class="line">
						<span class="name" title={t.name}>{t.name}</span>
						<span class="buttons">
							{#if t.status === 'conflict'}
								<button type="button" class="btn small" onclick={() => uploads.replace(t)}>{m.uploads_replace()}</button>
								<button type="button" class="btn btn-ghost small" onclick={() => uploads.dismiss(t)}>{m.uploads_skip()}</button>
							{:else if t.status === 'error'}
								<button type="button" class="btn small" onclick={() => uploads.retry(t)}>{m.uploads_retry()}</button>
							{/if}
							{#if t.status === 'queued' || t.status === 'uploading'}
								<button type="button" class="icon-btn small" title={m.uploads_cancel()} aria-label="{m.uploads_cancel()}: {t.name}" onclick={() => uploads.cancel(t)}>
									<Icon name="close" size={16} />
								</button>
							{:else if t.status !== 'conflict'}
								<button type="button" class="icon-btn small" title={m.uploads_dismiss()} aria-label="{m.uploads_dismiss()}: {t.name}" onclick={() => uploads.dismiss(t)}>
									<Icon name="close" size={16} />
								</button>
							{/if}
						</span>
					</div>
					{#if t.status === 'uploading' || t.status === 'queued'}
						<progress max="100" value={percent(t)} aria-label={t.name}>{percent(t)}%</progress>
					{/if}
					<span class="status" role={t.status === 'error' ? 'alert' : undefined}>{statusText(t)}</span>
				</li>
			{/each}
		</ul>
	</aside>
{/if}

<style>
	.panel {
		position: fixed;
		right: 20px;
		bottom: 20px;
		width: min(360px, calc(100vw - 40px));
		max-height: 50vh;
		display: flex;
		flex-direction: column;
		border-radius: var(--radius-lg);
		background: var(--surface);
		border: 1px solid var(--line-strong);
		box-shadow: 0 12px 32px rgb(0 0 0 / 0.45);
		z-index: 30;
	}
	header {
		display: flex;
		align-items: center;
		justify-content: space-between;
		padding: 8px 8px 8px 16px;
		border-bottom: 1px solid var(--line);
		font-weight: 600;
		font-size: 13px;
	}
	ul {
		list-style: none;
		margin: 0;
		padding: 0;
		overflow-y: auto;
	}
	li {
		display: flex;
		flex-direction: column;
		gap: 6px;
		padding: 10px 12px 10px 16px;
	}
	li + li {
		border-top: 1px solid var(--line);
	}
	.line {
		display: flex;
		align-items: center;
		gap: 8px;
	}
	.name {
		flex: 1;
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
		font-size: 13px;
	}
	.buttons {
		display: flex;
		gap: 4px;
		flex: none;
	}
	.status {
		font-size: 12px;
		color: var(--muted);
	}
	.done .status {
		color: var(--success);
	}
	.error .status,
	.conflict .status {
		color: var(--danger);
	}
	progress {
		width: 100%;
		height: 4px;
		appearance: none;
		border: 0;
		border-radius: 2px;
		background: var(--raised);
		overflow: hidden;
	}
	progress::-webkit-progress-bar {
		background: var(--raised);
	}
	progress::-webkit-progress-value {
		background: var(--accent);
	}
	progress::-moz-progress-bar {
		background: var(--accent);
	}
	.btn.small {
		height: 28px;
		padding: 0 10px;
		font-size: 12px;
	}
	.icon-btn.small {
		width: 28px;
		height: 28px;
	}
</style>
