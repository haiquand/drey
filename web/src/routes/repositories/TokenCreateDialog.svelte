<script lang="ts">
	// svelte-guard-ignore: $effect only resets local form state when the dialog opens; it never re-reads the state it writes.
	import Alert from '$lib/components/Alert.svelte';
	import Button from '$lib/components/Button.svelte';
	import Dialog from '$lib/components/Dialog.svelte';
	import Input from '$lib/components/Input.svelte';

	interface Props {
		open?: boolean;
		creating?: boolean;
		error?: string | null;
		onCreate: (input: { name: string; appendOnly: boolean }) => Promise<boolean>;
	}

	let { open = $bindable(false), creating = false, error = null, onCreate }: Props = $props();
	let name = $state('');
	let appendOnly = $state(false);

	$effect(() => {
		if (!open) return;
		name = '';
		appendOnly = false;
	});

	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		const created = await onCreate({ name, appendOnly });
		if (created) open = false;
	}
</script>

<Dialog
	bind:open
	title="Create Agent token"
	description="Tokens are scoped to this repository and can be revoked at any time."
>
	<form class="space-y-4" onsubmit={submit}>
		<div class="space-y-2">
			<label class="text-sm font-medium" for="token-name">Token name</label>
			<Input
				id="token-name"
				name="token-name"
				bind:value={name}
				placeholder="e.g. nightly-agent"
				autocomplete="off"
				required
			/>
		</div>
		<label class="flex items-start gap-3 rounded-lg border border-slate-200 p-3 dark:border-slate-800">
			<input
				type="checkbox"
				class="mt-0.5 h-4 w-4 rounded border-slate-300 text-indigo-600 focus:ring-indigo-500"
				bind:checked={appendOnly}
			/>
			<span>
				<span class="block text-sm font-medium">Append-only</span>
				<span class="block text-xs text-slate-500 dark:text-slate-400">
					Restrict this token to backup and append operations.
				</span>
			</span>
		</label>
		{#if error}<Alert variant="error" title="Token not created">{error}</Alert>{/if}
		<Alert variant="info">
			The plaintext token is shown exactly once after creation. Copy it immediately; Drey only stores
			a hash and cannot reveal it again.
		</Alert>
		<div class="flex justify-end">
			<Button type="submit" disabled={creating || name.trim() === ''}>
				{creating ? 'Creating…' : 'Create token'}
			</Button>
		</div>
	</form>
</Dialog>
