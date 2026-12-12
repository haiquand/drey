<script lang="ts">
	import { auth } from '$lib/auth.svelte';
	import Alert from './Alert.svelte';
	import Button from './Button.svelte';
	import Card from './Card.svelte';
	import Dialog from './Dialog.svelte';
	import Input from './Input.svelte';

	let token = $state('');
	let helpOpen = $state(false);
	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		await auth.login(token);
	}
</script>

<div class="flex min-h-screen items-center justify-center p-4">
	<Card class="w-full max-w-md p-6 md:p-8">
		<div class="flex items-center gap-3">
			<div class="flex h-11 w-11 items-center justify-center rounded-xl bg-indigo-600 text-lg font-bold text-white">D</div>
			<div><h1 class="text-xl font-semibold">Sign in to Drey</h1><p class="text-sm text-slate-500 dark:text-slate-400">Single-admin control plane access</p></div>
		</div>
		<form class="mt-6 space-y-4" onsubmit={submit}>
			<div class="space-y-2">
				<label class="text-sm font-medium" for="admin-token">Admin bearer token</label>
				<Input id="admin-token" name="token" type="password" bind:value={token} placeholder="Paste your DREY_ADMIN_TOKEN" autocomplete="off" spellcheck={false} required />
			</div>
			{#if auth.error}<Alert variant="error" title="Sign-in failed">{auth.error}</Alert>{/if}
			<Button type="submit" class="w-full" disabled={auth.loading}>{auth.loading ? 'Verifying…' : 'Sign in'}</Button>
		</form>
		<div class="mt-5 flex items-center justify-between gap-3">
			<p class="text-xs text-slate-500 dark:text-slate-400">The token is stored only in this browser.</p>
			<Button variant="ghost" size="sm" onclick={() => (helpOpen = true)}>Token help</Button>
		</div>
	</Card>
</div>

<Dialog bind:open={helpOpen} title="Where is my admin token?" description="Drey verifies the token against GET /api/v1/version.">
	<p>Use the value configured as <code class="rounded bg-slate-100 px-1 py-0.5 dark:bg-slate-800">DREY_ADMIN_TOKEN</code> or the contents of <code class="rounded bg-slate-100 px-1 py-0.5 dark:bg-slate-800">DREY_ADMIN_TOKEN_FILE</code>.</p>
	<p class="mt-3">A 401 means the token is missing, invalid, or expired. Sign in again with the current server token.</p>
</Dialog>
