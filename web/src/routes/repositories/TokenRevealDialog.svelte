<script lang="ts">
	// svelte-guard-ignore: $effect only resets local copy state when the dialog opens; it never re-reads the state it writes.
	import Alert from '$lib/components/Alert.svelte';
	import Button from '$lib/components/Button.svelte';
	import Dialog from '$lib/components/Dialog.svelte';
	import Input from '$lib/components/Input.svelte';

	interface Props {
		open?: boolean;
		tokenName?: string;
		plaintext?: string | null;
	}

	let { open = $bindable(false), tokenName = 'Agent token', plaintext = null }: Props = $props();
	let copied = $state(false);
	let copyError = $state<string | null>(null);

	$effect(() => {
		if (open) {
			copied = false;
			copyError = null;
		}
	});

	async function copy(): Promise<void> {
		if (!plaintext) return;
		try {
			await navigator.clipboard.writeText(plaintext);
			copied = true;
			copyError = null;
		} catch {
			copied = false;
			copyError = 'Copy failed. Select the token text and copy it manually.';
		}
	}
</script>

<Dialog
	bind:open
	title="Save your Agent token now"
	description={`The plaintext for “${tokenName}” is displayed only once.`}
>
	<div class="space-y-4">
		<Alert variant="warning" title="This cannot be viewed again">
			Copy the token before closing this dialog. Drey stores only a hash, so the plaintext cannot be
			recovered or displayed a second time.
		</Alert>
		<div class="space-y-2">
			<label class="text-sm font-medium" for="revealed-token">Plaintext token</label>
			<Input
				id="revealed-token"
				name="revealed-token"
				readonly
				value={plaintext ?? ''}
				class="font-mono text-xs"
				spellcheck={false}
			/>
		</div>
		<div class="flex flex-wrap items-center justify-end gap-3">
			{#if copied}<span class="text-sm text-emerald-600 dark:text-emerald-400">Copied to clipboard.</span>{/if}
			<Button variant="secondary" onclick={copy}>Copy token</Button>
		</div>
		{#if copyError}<Alert variant="error">{copyError}</Alert>{/if}
	</div>
</Dialog>
