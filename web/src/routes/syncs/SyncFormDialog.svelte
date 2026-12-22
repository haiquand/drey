<script lang="ts">
	import { untrack } from 'svelte';
	import Alert from '$lib/components/Alert.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Dialog from '$lib/components/Dialog.svelte';
	import { CodeBlock } from '$lib/components/ui/code-block';
	import { Input } from '$lib/components/ui/input';
	import * as Select from '$lib/components/ui/select';
	import { Textarea } from '$lib/components/ui/textarea';
	import {
		emptySyncForm,
		pollIntervalError,
		syncToForm,
		type GitSync,
		type SyncFormSubmitResult,
		type SyncFormValues,
		type WebhookSecretInfo
	} from '$lib/syncs/flow';

	interface Props {
		open?: boolean;
		mode: 'create' | 'edit';
		sync?: GitSync | null;
		saving?: boolean;
		error?: string | null;
		onSubmit: (values: SyncFormValues) => Promise<SyncFormSubmitResult>;
	}

	let {
		open = $bindable(false),
		mode,
		sync = null,
		saving = false,
		error = null,
		onSubmit
	}: Props = $props();

	let name = $state('');
	let repoUrl = $state('');
	let branch = $state('main');
	let scanPaths = $state('.');
	let authType = $state<string>('none');
	let authSecret = $state('');
	let pollIntervalSec = $state('0');
	let autoApply = $state(false);
	let autoApplyDeletes = $state(false);
	let enabled = $state(true);
	let createdSecret = $state<WebhookSecretInfo | null>(null);
	let lastKey = '';

	const pollIssue = $derived(pollIntervalError(pollIntervalSec));
	const needsToken = $derived(authType === 'token' && mode === 'create' && authSecret.trim() === '');
	const submitDisabled = $derived(saving || Boolean(pollIssue) || needsToken);

	$effect(() => {
		const isOpen = open;
		const currentMode = mode;
		const currentId = sync?.id ?? 'new';
		const currentKey = `${currentMode}:${currentId}`;
		if (!isOpen) {
			untrack(() => {
				lastKey = '';
				createdSecret = null;
				authSecret = '';
			});
			return;
		}
		if (currentKey === untrack(() => lastKey)) return;
		lastKey = currentKey;
		untrack(() => {
			const values = currentMode === 'edit' && sync ? syncToForm(sync) : emptySyncForm();
			name = values.name;
			repoUrl = values.repoUrl;
			branch = values.branch;
			scanPaths = values.scanPaths;
			authType = values.authType;
			authSecret = values.authSecret;
			pollIntervalSec = values.pollIntervalSec;
			autoApply = values.autoApply;
			autoApplyDeletes = values.autoApplyDeletes;
			enabled = values.enabled;
			createdSecret = null;
		});
	});

	function formValues(): SyncFormValues {
		return {
			name,
			repoUrl,
			branch,
			scanPaths,
			authType: authType === 'token' ? 'token' : 'none',
			authSecret,
			pollIntervalSec,
			autoApply,
			autoApplyDeletes,
			enabled
		};
	}

	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		if (submitDisabled) return;
		const result = await onSubmit(formValues());
		if (!result.ok) return;
		authSecret = '';
		if (result.secret) {
			createdSecret = result.secret;
			return;
		}
		open = false;
	}

	function closeAfterSecret(): void {
		createdSecret = null;
		open = false;
	}
</script>

<Dialog
	bind:open
	maxWidth="max-w-2xl"
	title={mode === 'create' ? 'Create GitOps sync' : 'Edit GitOps sync'}
	description={mode === 'create'
		? 'Pull declarative Bundle YAML from a Git repository and converge Drey after a reviewed plan.'
		: 'Update the repository, polling and auto-apply settings. Leave the PAT blank to keep the existing token.'}
>
	{#if createdSecret}
		<div class="space-y-4">
			<Alert variant="warning" title="Webhook secret shown once">
				Copy the webhook URL and secret now. The secret is <strong>shown once</strong> and cannot be
				retrieved again after this dialog closes; rotate the secret if you lose it.
			</Alert>
			<div class="space-y-2">
				<p class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
					Webhook URL for {createdSecret.syncName}
				</p>
				<CodeBlock code={createdSecret.webhookUrl} language="url" title="Webhook URL" />
			</div>
			<div class="space-y-2">
				<p class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
					One-time Webhook Secret
				</p>
				<CodeBlock code={createdSecret.webhookSecret} language="secret" title="Webhook Secret" />
			</div>
			<div class="flex justify-end">
				<Button onclick={closeAfterSecret}>Done</Button>
			</div>
		</div>
	{:else}
		<form class="space-y-4" onsubmit={submit}>
			<div class="space-y-2">
				<label class="text-sm font-medium" for="sync-name">
					Name<span class="ml-0.5 text-rose-500" aria-hidden="true">*</span>
				</label>
				<Input
					id="sync-name"
					name="name"
					bind:value={name}
					placeholder="e.g. prod-gitops"
					autocomplete="off"
					disabled={mode === 'edit'}
					class={mode === 'edit'
						? 'cursor-not-allowed bg-slate-100 text-slate-500 select-none dark:bg-slate-800/60'
						: ''}
					required
				/>
				{#if mode === 'edit'}
					<p class="text-xs text-slate-500 dark:text-slate-400">
						Sync names are immutable after creation because they identify the <code>git:&lt;name&gt;</code>
						managed_by owner.
					</p>
				{/if}
			</div>

			<div class="grid gap-4 sm:grid-cols-[minmax(0,1fr)_10rem]">
				<div class="space-y-2">
					<label class="text-sm font-medium" for="sync-repo-url">
						Repository URL<span class="ml-0.5 text-rose-500" aria-hidden="true">*</span>
					</label>
					<Input
						id="sync-repo-url"
						name="repo_url"
						bind:value={repoUrl}
						placeholder="https://github.com/org/infra.git or /srv/git/infra"
						autocomplete="off"
						spellcheck={false}
						required
					/>
				</div>
				<div class="space-y-2">
					<label class="text-sm font-medium" for="sync-branch">
						Branch<span class="ml-0.5 text-rose-500" aria-hidden="true">*</span>
					</label>
					<Input
						id="sync-branch"
						name="branch"
						bind:value={branch}
						placeholder="main"
						autocomplete="off"
						spellcheck={false}
						required
					/>
				</div>
			</div>

			<div class="space-y-2">
				<label class="text-sm font-medium" for="sync-scan-paths">Scan paths</label>
				<Textarea
					id="sync-scan-paths"
					name="scan_paths"
					bind:value={scanPaths}
					rows={3}
					placeholder="."
					spellcheck={false}
				/>
				<p class="text-xs text-slate-500 dark:text-slate-400">
					One path per line or comma separated. Defaults to <code>.</code> (the repository root).
				</p>
			</div>

			<div class="grid gap-4 sm:grid-cols-2">
				<div class="space-y-2">
					<label class="text-sm font-medium" for="sync-auth-type">Authentication</label>
					<Select.Root type="single" bind:value={authType}>
						<Select.Trigger
							id="sync-auth-type"
							name="auth_type"
							class="w-full"
							aria-label="Authentication type"
						>
							<span data-slot="select-value">
								{authType === 'token' ? 'token (HTTPS PAT)' : 'none (public or local repo)'}
							</span>
						</Select.Trigger>
						<Select.Content>
							<Select.Item value="none" label="none (public or local repo)">
								none (public or local repo)
							</Select.Item>
							<Select.Item value="token" label="token (HTTPS PAT)">
								token (HTTPS PAT)
							</Select.Item>
						</Select.Content>
					</Select.Root>
				</div>
				<div class="space-y-2">
					<label class="text-sm font-medium" for="sync-poll-interval">
						Poll interval (seconds)
					</label>
					<Input
						id="sync-poll-interval"
						name="poll_interval_sec"
						type="text"
						inputmode="numeric"
						bind:value={pollIntervalSec}
						placeholder="0 (disabled) or >= 60"
						autocomplete="off"
						spellcheck={false}
					/>
					{#if pollIssue}
						<p class="text-xs text-rose-600 dark:text-rose-400">{pollIssue}</p>
					{:else}
						<p class="text-xs text-slate-500 dark:text-slate-400">
							Use <code>0</code> to disable polling, or at least <code>60</code> seconds.
						</p>
					{/if}
				</div>
			</div>

			{#if authType === 'token'}
				<div class="space-y-2">
					<label class="text-sm font-medium" for="sync-auth-secret">
						Personal access token{#if mode === 'create'}<span
								class="ml-0.5 text-rose-500"
								aria-hidden="true">*</span
							>{/if}
					</label>
					<Input
						id="sync-auth-secret"
						name="auth_secret"
						type="password"
						bind:value={authSecret}
						placeholder={mode === 'edit'
							? 'Leave blank to keep the existing PAT'
							: 'HTTPS personal access token'}
						autocomplete="new-password"
						spellcheck={false}
						required={mode === 'create'}
					/>
					<p class="text-xs text-slate-500 dark:text-slate-400">
						The PAT is sealed at rest, never returned, and never written to <code>.git/config</code>.
						{mode === 'edit' ? 'A blank value keeps the current token.' : ''}
					</p>
				</div>
			{/if}

			<div class="space-y-3 rounded-xl border border-slate-200 p-4 dark:border-slate-800">
				<div class="flex items-center gap-2">
					<Badge variant="muted">Policy</Badge>
					<span class="text-xs text-slate-500 dark:text-slate-400">
						High-risk plans always stop for manual approval even when auto-apply is enabled.
					</span>
				</div>
				<label class="flex items-start gap-2 text-sm">
					<input
						type="checkbox"
						bind:checked={autoApply}
						class="mt-0.5 h-4 w-4 rounded border-slate-300 text-indigo-600 focus:ring-indigo-500"
					/>
					<span>
						<span class="font-medium">Auto-apply</span>
						<span class="block text-xs text-slate-500 dark:text-slate-400">
							Apply safe plans automatically after poll or webhook triggers.
						</span>
					</span>
				</label>
				<label class="flex items-start gap-2 text-sm">
					<input
						type="checkbox"
						bind:checked={autoApplyDeletes}
						class="mt-0.5 h-4 w-4 rounded border-slate-300 text-indigo-600 focus:ring-indigo-500"
					/>
					<span>
						<span class="font-medium">Auto-apply deletes</span>
						<span class="block text-xs text-slate-500 dark:text-slate-400">
							Allow automatic apply when the plan contains delete items.
						</span>
					</span>
				</label>
				<label class="flex items-start gap-2 text-sm">
					<input
						type="checkbox"
						bind:checked={enabled}
						class="mt-0.5 h-4 w-4 rounded border-slate-300 text-indigo-600 focus:ring-indigo-500"
					/>
					<span>
						<span class="font-medium">Enabled</span>
						<span class="block text-xs text-slate-500 dark:text-slate-400">
							Allow manual plans, polling and webhook triggers for this sync.
						</span>
					</span>
				</label>
			</div>

			{#if error}<Alert variant="error" title="Sync not saved">{error}</Alert>{/if}

			<div class="flex justify-end gap-2">
				<Button variant="outline" disabled={saving} onclick={() => (open = false)}>Cancel</Button>
				<Button type="submit" disabled={submitDisabled}>
					{saving ? 'Saving…' : mode === 'create' ? 'Create sync' : 'Save changes'}
				</Button>
			</div>
		</form>
	{/if}
</Dialog>
