<script lang="ts">
	import { untrack } from 'svelte';
	import Alert from '$lib/components/Alert.svelte';
	import Button from '$lib/components/Button.svelte';
	import Dialog from '$lib/components/Dialog.svelte';
	import Input from '$lib/components/Input.svelte';
	import CodeBlock from '$lib/components/ui/code-block/code-block.svelte';
	import {
		agentStartupCommand,
		type Agent,
		type AgentTokenCreation
	} from '$lib/agents/flow';

	interface Props {
		open?: boolean;
		creating?: boolean;
		error?: string | null;
		serverOrigin?: string;
		onCreate: (name: string) => Promise<AgentTokenCreation | null>;
	}

	let {
		open = $bindable(false),
		creating = false,
		error = null,
		serverOrigin = '',
		onCreate
	}: Props = $props();

	let name = $state('');
	let created = $state<{ agent: Agent; token: string; command: string } | null>(null);
	let copied = $state(false);
	let copyError = $state<string | null>(null);

	// Reset local form/reveal state when the dialog opens or closes. Secrets are
	// dropped from component state as soon as the dialog closes.
	$effect(() => {
		if (open) {
			untrack(() => {
				name = '';
				created = null;
				copied = false;
				copyError = null;
			});
		} else {
			untrack(() => {
				created = null;
				copied = false;
				copyError = null;
			});
		}
	});

	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		if (creating || created) return;
		const result = await onCreate(name);
		if (!result) return;
		created = {
			agent: result.agent,
			token: result.token,
			command: agentStartupCommand(serverOrigin, result.token)
		};
		copied = false;
		copyError = null;
	}

	async function copyToken(): Promise<void> {
		if (!created) return;
		try {
			if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
				await navigator.clipboard.writeText(created.token);
			} else {
				throw new Error('clipboard unavailable');
			}
			copied = true;
			copyError = null;
		} catch {
			copied = false;
			copyError = 'Copy failed. Select the token and copy it manually.';
		}
	}
</script>

<Dialog
	bind:open
	maxWidth="max-w-2xl"
	title="Create Agent"
	description="Register a remote execution node. It receives a one-time token to connect over WebSocket."
>
	{#if created}
		<div class="space-y-4">
			<Alert variant="warning" title="This token is shown once">
				Copy the token and startup command now. Drey stores only a hash; the plaintext
				<code class="font-mono">drey_ag_</code> token cannot be viewed again.
			</Alert>
			<div class="space-y-2">
				<label class="text-sm font-medium" for="agent-created-token">Agent token</label>
				<Input
					id="agent-created-token"
					name="agent-created-token"
					readonly
					value={created.token}
					class="font-mono text-xs"
					spellcheck={false}
				/>
				<p class="text-xs text-slate-500 dark:text-slate-400">
					Agent: {created.agent.name} · prefix {created.agent.token_prefix}
				</p>
			</div>
			<div class="space-y-2">
				<p class="text-sm font-medium">Startup command</p>
				<CodeBlock code={created.command} language="bash" title="Run on the remote host" />
			</div>
			<div class="flex flex-wrap items-center justify-end gap-3">
				{#if copied}
					<span class="text-sm text-emerald-600 dark:text-emerald-400">Copied to clipboard.</span>
				{/if}
				<Button variant="secondary" onclick={copyToken}>Copy token</Button>
				<Button onclick={() => (open = false)}>Done</Button>
			</div>
			{#if copyError}<Alert variant="error">{copyError}</Alert>{/if}
		</div>
	{:else}
		<form class="space-y-4" onsubmit={submit}>
			<div class="space-y-2">
				<label class="text-sm font-medium" for="agent-name">
					Agent name<span class="ml-0.5 text-rose-500" aria-hidden="true">*</span>
				</label>
				<Input
					id="agent-name"
					name="agent-name"
					bind:value={name}
					placeholder="e.g. nas-backup"
					autocomplete="off"
					required
				/>
				<p class="text-xs text-slate-500 dark:text-slate-400">
					Names are unique and identify the node in backup execution settings.
				</p>
			</div>
			{#if error}<Alert variant="error" title="Agent not created">{error}</Alert>{/if}
			<Alert variant="info">
				The plaintext token is shown exactly once after creation. It is never stored in browser
				storage or returned by list endpoints.
			</Alert>
			<div class="flex justify-end">
				<Button type="submit" disabled={creating || name.trim() === ''}>
					{creating ? 'Creating…' : 'Create agent'}
				</Button>
			</div>
		</form>
	{/if}
</Dialog>
