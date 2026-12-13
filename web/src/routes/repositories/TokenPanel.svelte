<script lang="ts">
	import Alert from '$lib/components/Alert.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Card from '$lib/components/Card.svelte';
	import { tokenMasked, type RepoToken } from '$lib/repositories/flow';

	interface Props {
		tokens: RepoToken[];
		loading?: boolean;
		error?: string | null;
		busy?: boolean;
		onCreate: () => void;
		onRevoke: (token: RepoToken) => void;
	}

	let { tokens, loading = false, error = null, busy = false, onCreate, onRevoke }: Props = $props();

	const dateFormatter = new Intl.DateTimeFormat(undefined, {
		dateStyle: 'medium',
		timeStyle: 'short'
	});

	function formatDate(value: string): string {
		const date = new Date(value);
		return Number.isNaN(date.getTime()) ? value : dateFormatter.format(date);
	}
</script>

<Card>
	<div class="flex flex-wrap items-start justify-between gap-3 border-b border-slate-200 p-5 dark:border-slate-800">
		<div>
			<h2 class="text-base font-semibold">Agent tokens</h2>
			<p class="mt-1 text-sm text-slate-500 dark:text-slate-400">
				Tokens are scoped to this repository. Plaintext is revealed only when a token is created.
			</p>
		</div>
		<Button size="sm" onclick={onCreate}>Create token</Button>
	</div>

	<div class="p-5">
		{#if error}
			<Alert variant="error" title="Token operation failed">{error}</Alert>
		{/if}

		{#if loading}
			<p class="text-sm text-slate-500 dark:text-slate-400">Loading tokens…</p>
		{:else if tokens.length === 0}
			<div class="rounded-xl border border-dashed border-slate-300 p-6 text-center dark:border-slate-700">
				<p class="text-sm font-medium">No Agent tokens yet</p>
				<p class="mt-1 text-sm text-slate-500 dark:text-slate-400">
					Create a token so an Agent can back up to this repository.
				</p>
			</div>
		{:else}
			<ul class="divide-y divide-slate-200 dark:divide-slate-800">
				{#each tokens as token (token.id)}
					<li class="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0">
						<div class="min-w-0">
							<div class="flex flex-wrap items-center gap-2">
								<p class="truncate text-sm font-medium">{token.name}</p>
								{#if token.append_only}<Badge variant="muted">append-only</Badge>{/if}
								{#if token.revoked_at}
									<Badge variant="danger">revoked</Badge>
								{:else}
									<Badge variant="success">active</Badge>
								{/if}
							</div>
							<p class="mt-1 font-mono text-xs text-slate-600 dark:text-slate-300">
								{tokenMasked(token)}
							</p>
							<p class="mt-1 text-xs text-slate-500 dark:text-slate-400">
								Created {formatDate(token.created_at)}
								{#if token.fingerprint}· fingerprint {token.fingerprint}{/if}
								{#if token.revoked_at}· revoked {formatDate(token.revoked_at)}{/if}
							</p>
						</div>
						<Button
							variant="outline"
							size="sm"
							class="text-rose-600 dark:text-rose-400"
							disabled={busy || Boolean(token.revoked_at)}
							onclick={() => onRevoke(token)}
						>
							Revoke
						</Button>
					</li>
				{/each}
			</ul>
		{/if}
	</div>
</Card>
