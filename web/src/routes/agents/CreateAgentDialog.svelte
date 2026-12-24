<script lang="ts">
	import { toast } from 'svelte-sonner';
	import CheckIcon from '@lucide/svelte/icons/check';
	import ContainerIcon from '@lucide/svelte/icons/container';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import TerminalIcon from '@lucide/svelte/icons/terminal';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import * as Alert from '$lib/components/ui/alert';
	import * as AlertDialog from '$lib/components/ui/alert-dialog';
	import { Button } from '$lib/components/ui/button';
	import * as Dialog from '$lib/components/ui/dialog';
	import { Input } from '$lib/components/ui/input';
	import { copyTextToClipboard } from '$lib/components/clipboard';
	import { i18n } from '$lib/i18n/index.svelte';
	import {
		agentCliCommand,
		agentDockerCommand,
		agentTokenMask,
		validateAgentName,
		type Agent,
		type AgentTokenCreation
	} from '$lib/agents/flow';
	import { cn } from '$lib/utils';

	interface Props {
		open?: boolean;
		agents?: Agent[];
		creating?: boolean;
		error?: string | null;
		serverOrigin?: string;
		onCreate: (name: string) => Promise<AgentTokenCreation | null>;
	}

	let {
		open = $bindable(false),
		agents = [],
		creating = false,
		error = null,
		serverOrigin = '',
		onCreate
	}: Props = $props();

	let step = $state<1 | 2>(1);
	let name = $state('');
	let created = $state<{ agent: Agent; token: string } | null>(null);
	let copied = $state(false);
	let tab = $state<'cli' | 'docker'>('cli');
	let guardOpen = $state(false);
	let copyError = $state<string | null>(null);

	const nameValidation = $derived(validateAgentName(name, agents));
	const canSubmit = $derived(nameValidation === 'ok' && !creating && !created);
	const command = $derived.by(() => {
		if (!created) return '';
		return tab === 'docker'
			? agentDockerCommand(serverOrigin, created.token)
			: agentCliCommand(serverOrigin, created.token);
	});

	const validationMessage = $derived.by(() => {
		if (name.length === 0) return '';
		switch (nameValidation) {
			case 'required':
				return i18n.t('agents.register.nameRequired');
			case 'invalid':
				return i18n.t('agents.register.nameInvalid');
			case 'duplicate':
				return i18n.t('agents.register.nameDuplicate', { name: name.trim() });
			default:
				return i18n.t('agents.register.nameAvailable');
		}
	});

	function resetForm(): void {
		step = 1;
		name = '';
		created = null;
		copied = false;
		tab = 'cli';
		guardOpen = false;
		copyError = null;
	}

	function closeNow(): void {
		open = false;
		resetForm();
	}

	function requestClose(): void {
		if (step === 2 && created && !copied) {
			open = false;
			guardOpen = true;
			return;
		}
		closeNow();
	}

	function handleOpenChange(next: boolean): void {
		if (next) {
			open = true;
			return;
		}
		requestClose();
	}

	function resumeCopy(): void {
		guardOpen = false;
		open = true;
	}

	function closeAnyway(): void {
		guardOpen = false;
		closeNow();
	}

	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		if (!canSubmit) return;
		const result = await onCreate(name.trim());
		if (!result) return;
		created = { agent: result.agent, token: result.token };
		step = 2;
		copied = false;
		tab = 'cli';
		copyError = null;
	}

	async function copyToken(): Promise<void> {
		if (!created) return;
		if (await copyTextToClipboard(created.token)) {
			copied = true;
			copyError = null;
			toast.success(i18n.t('agents.register.tokenCopied'));
		} else {
			copyError = i18n.t('agents.register.copyFailed');
		}
	}

	async function copyCommand(): Promise<void> {
		if (!command) return;
		if (await copyTextToClipboard(command)) {
			copied = true;
			copyError = null;
			toast.success(i18n.t('agents.register.commandCopied'));
		} else {
			copyError = i18n.t('agents.register.copyFailed');
		}
	}
</script>

<Dialog.Root open={open} onOpenChange={handleOpenChange}>
	<Dialog.Content class="max-h-[90vh] overflow-y-auto sm:max-w-2xl">
		<Dialog.Header>
			<Dialog.Title>
				{step === 2 && created
					? `${i18n.t('agents.register.dialogTitle')} · ${created.agent.name}`
					: i18n.t('agents.register.dialogTitle')}
			</Dialog.Title>
			<Dialog.Description>
				{#if step === 2 && created}
					<span class="font-mono text-xs">{agentTokenMask(created.agent)}</span>
				{:else}
					{i18n.t('agents.register.subtitle')}
				{/if}
			</Dialog.Description>
		</Dialog.Header>

		<div class="flex flex-wrap items-center gap-1.5">
			<span
				class={cn(
					'inline-flex items-center whitespace-nowrap rounded-full px-2.5 py-0.5 text-[11px] font-medium',
					step === 1
						? 'bg-primary text-primary-foreground'
						: 'bg-muted text-muted-foreground'
				)}
			>
				{i18n.t('agents.register.step1')}
			</span>
			<span class="text-xs text-muted-foreground" aria-hidden="true">›</span>
			<span
				class={cn(
					'inline-flex items-center whitespace-nowrap rounded-full px-2.5 py-0.5 text-[11px] font-medium',
					step === 2
						? 'bg-primary text-primary-foreground'
						: 'bg-muted text-muted-foreground'
				)}
			>
				{i18n.t('agents.register.step2')}
			</span>
		</div>

		{#if step === 1}
			<form class="space-y-4" onsubmit={submit} novalidate>
				<div class="space-y-2">
					<label class="text-xs font-medium" for="agent-name">
						{i18n.t('agents.register.nameLabel')}
					</label>
					<div class="relative">
						<Input
							id="agent-name"
							name="agent-name"
							bind:value={name}
							placeholder={i18n.t('agents.register.namePlaceholder')}
							autocomplete="off"
							spellcheck={false}
							disabled={creating}
							class={cn(
								'pr-10 font-mono',
								name.length > 0 &&
									(nameValidation === 'ok'
										? 'border-emerald-400'
										: 'border-rose-400')
							)}
						/>
						{#if nameValidation === 'ok'}
							<CheckIcon
								class="pointer-events-none absolute top-1/2 right-3.5 size-4 -translate-y-1/2 text-emerald-500"
								aria-hidden="true"
							/>
						{/if}
					</div>
					{#if validationMessage}
						<p
							class={cn(
								'text-[11px]',
								nameValidation === 'ok'
									? 'text-emerald-600 dark:text-emerald-400'
									: 'text-rose-600 dark:text-rose-400'
							)}
						>
							{validationMessage}
						</p>
					{/if}
					<p class="text-[11px] text-muted-foreground">
						{i18n.t('agents.register.nameHint')}
					</p>
				</div>

				{#if error}
					<Alert.Root variant="destructive">
						<Alert.Title>{i18n.t('agents.register.errorTitle')}</Alert.Title>
						<Alert.Description>{error}</Alert.Description>
					</Alert.Root>
				{/if}

				<Dialog.Footer>
					<Button type="button" variant="outline" disabled={creating} onclick={closeNow}>
						{i18n.t('agents.register.cancel')}
					</Button>
					<Button type="submit" disabled={!canSubmit}>
						{creating
							? i18n.t('agents.register.creating')
							: i18n.t('agents.register.create')}
					</Button>
				</Dialog.Footer>
			</form>
		{:else if created}
			<div class="space-y-4">
				<div
					class="flex items-start gap-2.5 rounded-2xl border border-amber-300 bg-amber-50 px-4 py-3 dark:border-amber-800 dark:bg-amber-950/40"
				>
					<TriangleAlertIcon
						class="mt-px size-4 shrink-0 text-amber-600 dark:text-amber-400"
						aria-hidden="true"
					/>
					<div>
						<p class="text-xs font-semibold text-amber-900 dark:text-amber-200">
							{i18n.t('agents.register.revealTitle')}
						</p>
						<p class="mt-0.5 text-[11px] leading-relaxed text-amber-800 dark:text-amber-300/90">
							{i18n.t('agents.register.revealWarning')}
						</p>
					</div>
				</div>

				<div>
					<div class="flex items-center justify-between gap-2">
						<span class="text-xs font-medium">{i18n.t('agents.register.tokenLabel')}</span>
						<Button type="button" variant="outline" size="sm" onclick={() => void copyToken()}>
							<CopyIcon class="size-3.5" aria-hidden="true" />
							{i18n.t('agents.register.copyToken')}
						</Button>
					</div>
					<div
						class="mt-2 rounded-2xl border border-border bg-muted px-4 py-3 font-mono text-xs leading-relaxed break-all select-all"
					>
						<code id="agent-created-token">{created.token}</code>
					</div>
				</div>

				<div>
					<div class="flex flex-wrap items-center justify-between gap-2">
						<div
							class="inline-flex gap-0.5 rounded-full border border-border bg-muted p-0.5"
							role="tablist"
							aria-label={i18n.t('agents.register.tabsLabel')}
						>
							<button
								type="button"
								role="tab"
								aria-selected={tab === 'cli'}
								class={cn(
									'inline-flex items-center gap-1.5 whitespace-nowrap rounded-full px-3.5 py-1.5 text-xs font-medium transition-colors',
									tab === 'cli'
										? 'bg-card text-foreground shadow-sm dark:bg-zinc-800'
										: 'text-muted-foreground hover:text-foreground'
								)}
								onclick={() => (tab = 'cli')}
							>
								<TerminalIcon class="size-3.5" aria-hidden="true" />
								{i18n.t('agents.register.tabCli')}
							</button>
							<button
								type="button"
								role="tab"
								aria-selected={tab === 'docker'}
								class={cn(
									'inline-flex items-center gap-1.5 whitespace-nowrap rounded-full px-3.5 py-1.5 text-xs font-medium transition-colors',
									tab === 'docker'
										? 'bg-card text-foreground shadow-sm dark:bg-zinc-800'
										: 'text-muted-foreground hover:text-foreground'
								)}
								onclick={() => (tab = 'docker')}
							>
								<ContainerIcon class="size-3.5" aria-hidden="true" />
								{i18n.t('agents.register.tabDocker')}
							</button>
						</div>
						<Button type="button" variant="outline" size="sm" onclick={() => void copyCommand()}>
							<CopyIcon class="size-3.5" aria-hidden="true" />
							{i18n.t('agents.register.copyCommand')}
						</Button>
					</div>
					<div
						class="mt-2 overflow-x-auto rounded-2xl border border-zinc-800 bg-zinc-950 px-4 py-3.5 text-zinc-100"
						data-slot="agent-startup-command"
					>
						<pre data-slot="code-block" class="font-mono text-[11px] leading-relaxed whitespace-pre"><code>{command}</code></pre>
					</div>
					<p class="mt-2 text-[11px] text-muted-foreground">
						{i18n.t('agents.register.serverHint')}
					</p>
				</div>

				{#if copyError}
					<p class="text-xs text-rose-600 dark:text-rose-400">{copyError}</p>
				{/if}

				<Dialog.Footer>
					<Button type="button" onclick={requestClose}>
						{i18n.t('agents.register.done')}
					</Button>
				</Dialog.Footer>
			</div>
		{/if}
	</Dialog.Content>
</Dialog.Root>

<AlertDialog.Root
	open={guardOpen}
	onOpenChange={(next) => {
		if (!next) resumeCopy();
	}}
>
	<AlertDialog.Content class="sm:max-w-md">
		<AlertDialog.Header>
			<AlertDialog.Title>{i18n.t('agents.register.guardTitle')}</AlertDialog.Title>
			<AlertDialog.Description>
				{i18n.t('agents.register.guardDescription')}
			</AlertDialog.Description>
		</AlertDialog.Header>
		<AlertDialog.Footer>
			<AlertDialog.Cancel variant="outline">
				{i18n.t('agents.register.guardContinue')}
			</AlertDialog.Cancel>
			<Button
				type="button"
				variant="destructive"
				class="bg-rose-600 text-white hover:bg-rose-700"
				onclick={closeAnyway}
			>
				{i18n.t('agents.register.guardClose')}
			</Button>
		</AlertDialog.Footer>
	</AlertDialog.Content>
</AlertDialog.Root>
