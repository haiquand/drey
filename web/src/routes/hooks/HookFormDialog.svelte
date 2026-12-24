<script lang="ts">
	import { untrack } from 'svelte';
	import * as Alert from '$lib/components/ui/alert';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import * as Dialog from '$lib/components/ui/dialog';
	import { Input } from '$lib/components/ui/input';
	import { Textarea } from '$lib/components/ui/textarea';
	import { semanticAlertClass } from '$lib/semantic-alert';
	import {
		HOOK_METHODS,
		emptyHookForm,
		hookToForm,
		type Hook,
		type HookFormValues,
		type HookMethod,
		type HookTestState
	} from '$lib/hooks/flow';

	interface Props {
		open?: boolean;
		mode: 'create' | 'edit';
		hook?: Hook | null;
		saving?: boolean;
		testing?: boolean;
		error?: string | null;
		testResult?: HookTestState | null;
		onSubmit: (values: HookFormValues) => Promise<boolean>;
		onTest?: (values: HookFormValues) => Promise<boolean>;
	}

	let {
		open = $bindable(false),
		mode,
		hook = null,
		saving = false,
		testing = false,
		error = null,
		testResult = null,
		onSubmit,
		onTest
	}: Props = $props();

	let name = $state('');
	let method = $state<HookMethod>('POST');
	let url = $state('');
	let headers = $state('');
	let bodyTemplate = $state('');
	let secret = $state('');
	let secretHeader = $state('');
	let secretPrefix = $state('');
	let enabled = $state(true);
	let lastKey = $state('');

	$effect(() => {
		const isOpen = open;
		const key = isOpen ? (hook?.id ?? 'new') : '';
		if (key === untrack(() => lastKey)) return;
		untrack(() => {
			lastKey = key;
			if (!isOpen) {
				// Clear transient secret whenever the dialog closes.
				secret = '';
				return;
			}
			const values = hook ? hookToForm(hook) : emptyHookForm();
			name = values.name;
			method = values.method;
			url = values.url;
			headers = values.headers;
			bodyTemplate = values.bodyTemplate;
			secret = values.secret;
			secretHeader = values.secretHeader;
			secretPrefix = values.secretPrefix;
			enabled = values.enabled;
		});
	});

	const canTest = $derived(mode === 'create' ? url.trim() !== '' : Boolean(hook));

	function formValues(): HookFormValues {
		return {
			name,
			type: 'http',
			method,
			url,
			headers,
			bodyTemplate,
			secret,
			secretHeader,
			secretPrefix,
			enabled
		};
	}

	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		const saved = await onSubmit(formValues());
		// The secret is write-only: never keep it in component state after submit.
		secret = '';
		if (saved) open = false;
	}

	async function testCurrent(): Promise<void> {
		await onTest?.(formValues());
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content class="max-h-[90vh] overflow-y-auto sm:max-w-2xl">
		<Dialog.Header>
			<Dialog.Title class="text-lg font-semibold">
				{mode === 'create' ? 'Create hook' : 'Edit hook'}
			</Dialog.Title>
			<Dialog.Description>
				{mode === 'create'
					? 'Send a generic HTTP request at job lifecycle boundaries.'
					: 'Update the HTTP request. Leave the secret blank to keep the stored one.'}
			</Dialog.Description>
		</Dialog.Header>

		<form class="space-y-4" onsubmit={submit}>
			<div class="flex flex-wrap items-center gap-2">
				<div class="min-w-0 flex-1 space-y-2">
					<label class="text-sm font-medium" for="hook-name">
						Name<span class="ml-0.5 text-rose-500" aria-hidden="true">*</span>
					</label>
					<Input id="hook-name" bind:value={name} placeholder="slack-notify" autocomplete="off" required />
				</div>
				{#if mode === 'edit'}
					<Badge
						variant="outline"
						class={hook?.has_secret
							? 'mt-6 border-transparent bg-emerald-50 text-emerald-700 dark:bg-emerald-500/10 dark:text-emerald-300'
							: 'mt-6 border-transparent bg-muted text-muted-foreground'}
					>
						{hook?.has_secret ? 'secret configured' : 'no secret'}
					</Badge>
				{/if}
			</div>

			<div class="grid gap-4 sm:grid-cols-[8rem_1fr]">
				<div class="space-y-2">
					<label class="text-sm font-medium" for="hook-method">
						Method<span class="ml-0.5 text-rose-500" aria-hidden="true">*</span>
					</label>
					<select
						id="hook-method"
						bind:value={method}
						required
						class="h-10 w-full rounded-lg border border-slate-300 bg-white px-3 text-sm text-slate-900 shadow-sm outline-none transition focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/20 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
					>
						{#each HOOK_METHODS as option (option)}
							<option value={option}>{option}</option>
						{/each}
					</select>
				</div>
				<div class="space-y-2">
					<label class="text-sm font-medium" for="hook-url">
						URL<span class="ml-0.5 text-rose-500" aria-hidden="true">*</span>
					</label>
					<Input
						id="hook-url"
						bind:value={url}
						placeholder="https://hooks.example/notify"
						autocomplete="off"
						spellcheck={false}
						required
					/>
				</div>
			</div>

			<div class="space-y-2">
				<label class="text-sm font-medium" for="hook-headers">Headers</label>
				<Textarea
					id="hook-headers"
					bind:value={headers}
					rows={3}
					spellcheck={false}
					placeholder="X-Environment: prod"
					class="font-mono text-xs"
				/>
				<p class="text-xs text-slate-500 dark:text-slate-400">One <code>Name: value</code> pair per line.</p>
			</div>

			<div class="space-y-2">
				<label class="text-sm font-medium" for="hook-body">Body template</label>
				<Textarea
					id="hook-body"
					bind:value={bodyTemplate}
					rows={4}
					spellcheck={false}
					placeholder={'{"status":"{{status}}","run":"{{run_id}}"}'}
					class="font-mono text-xs"
				/>
				<p class="text-xs text-slate-500 dark:text-slate-400">
					Placeholders: <code>{'{{job_name}}'}</code>, <code>{'{{run_id}}'}</code>,
					<code>{'{{status}}'}</code>, <code>{'{{error_msg}}'}</code>.
				</p>
			</div>

			<div class="space-y-2">
				<label class="text-sm font-medium" for="hook-secret">Shared secret</label>
				<Input
					id="hook-secret"
					type="password"
					bind:value={secret}
					placeholder={hook?.has_secret
						? 'Leave blank to keep the existing secret'
						: 'Optional secret sent in the configured header'}
					autocomplete="new-password"
					spellcheck={false}
				/>
				<p class="text-xs text-slate-500 dark:text-slate-400">
					Write-only: Drey never returns the secret. A blank field keeps the stored value on edit.
				</p>
			</div>

			<div class="grid gap-4 sm:grid-cols-2">
				<div class="space-y-2">
					<label class="text-sm font-medium" for="hook-secret-header">Secret header</label>
					<Input
						id="hook-secret-header"
						bind:value={secretHeader}
						placeholder="Authorization (default)"
						autocomplete="off"
						spellcheck={false}
					/>
				</div>
				<div class="space-y-2">
					<label class="text-sm font-medium" for="hook-secret-prefix">Secret prefix</label>
					<Input
						id="hook-secret-prefix"
						bind:value={secretPrefix}
						placeholder="Bearer (default)"
						autocomplete="off"
						spellcheck={false}
					/>
				</div>
			</div>

			<label class="flex items-center gap-2 text-sm">
				<input
					type="checkbox"
					bind:checked={enabled}
					class="h-4 w-4 rounded border-slate-300 text-indigo-600 focus:ring-indigo-500"
				/>
				Enabled — dispatch this hook at lifecycle boundaries.
			</label>

			{#if testResult}
				<Alert.Root class={semanticAlertClass.success}>
					<Alert.Title>Hook test succeeded</Alert.Title>
					<Alert.Description>
						{testResult.label ?? hook?.name ?? testResult.hookId} returned HTTP {testResult.statusCode} in {testResult.durationMs} ms.
					</Alert.Description>
				</Alert.Root>
			{/if}
			{#if error}
				<Alert.Root variant="destructive">
					<Alert.Title>Hook not saved</Alert.Title>
					<Alert.Description>{error}</Alert.Description>
				</Alert.Root>
			{/if}

			<Dialog.Footer>
				{#if onTest}
					<Button
						variant="secondary"
						onclick={() => void testCurrent()}
						disabled={saving || testing || !canTest}
						title={mode === 'create'
							? 'Send a test request with the current form (not saved)'
							: 'Send a test request with the stored config'}
					>
						{testing ? 'Testing…' : 'Test hook'}
					</Button>
				{/if}
				<Button type="submit" disabled={saving}>
					{saving ? 'Saving…' : mode === 'create' ? 'Create hook' : 'Save changes'}
				</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>
