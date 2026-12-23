<script lang="ts">
	// svelte-guard-ignore: $effect only resets the typed confirmation when the dialog opens.
	import { untrack } from 'svelte';
	import * as AlertDialog from '$lib/components/ui/alert-dialog';
	import * as Alert from '$lib/components/ui/alert';
	import { Button } from '$lib/components/ui/button';
	import { Input } from '$lib/components/ui/input';
	import { i18n } from '$lib/i18n/index.svelte';
	import {
		activeTokens,
		cascadeGrantNames,
		cascadeTokenNames,
		type AgentGrantRef,
		type RepoToken
	} from '$lib/repositories/flow';

	interface Props {
		open?: boolean;
		repositoryName: string;
		tokens?: RepoToken[];
		grants?: AgentGrantRef[];
		loadingCascade?: boolean;
		linkedBackups?: string[];
		busy?: boolean;
		error?: string | null;
		onConfirm: () => void | Promise<void>;
	}

	let {
		open = $bindable(false),
		repositoryName,
		tokens = [],
		grants = [],
		loadingCascade = false,
		linkedBackups = [],
		busy = false,
		error = null,
		onConfirm
	}: Props = $props();

	let typed = $state('');
	let lastKey = '';

	$effect(() => {
		const key = open ? repositoryName : '';
		if (key === lastKey) return;
		lastKey = key;
		if (!open) return;
		untrack(() => {
			typed = '';
		});
	});

	const matches = $derived(typed === repositoryName);
	const tokenNames = $derived(cascadeTokenNames({ tokens: activeTokens(tokens) }));
	const grantNames = $derived(cascadeGrantNames({ grants }));
	const hasCascade = $derived(tokenNames.length > 0 || grantNames.length > 0);
	const confirmDisabled = $derived(
		!matches || busy || loadingCascade || linkedBackups.length > 0
	);

	function submitConfirm(): void {
		if (confirmDisabled) return;
		void onConfirm();
	}
</script>

<AlertDialog.Root bind:open>
	<AlertDialog.Content class="sm:max-w-lg">
		<AlertDialog.Header>
			<AlertDialog.Title>
				{i18n.t('repositories.delete.title', { name: repositoryName })}
			</AlertDialog.Title>
			<AlertDialog.Description>
				{i18n.t('repositories.delete.description')}
			</AlertDialog.Description>
		</AlertDialog.Header>

		<div class="space-y-3">
			{#if loadingCascade}
				<p class="text-xs text-muted-foreground">{i18n.t('repositories.delete.loadingCascade')}</p>
			{:else if hasCascade}
				<div
					class="space-y-2 rounded-2xl border border-amber-300 bg-amber-50/80 px-4 py-3 text-xs text-amber-900 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-200"
				>
					<p class="font-semibold">{i18n.t('repositories.delete.cascadeTitle')}</p>
					{#if tokenNames.length > 0}
						<p>
							{i18n.t('repositories.delete.cascadeTokens', {
								n: tokenNames.length,
								names: tokenNames.join(', ')
							})}
						</p>
					{/if}
					{#if grantNames.length > 0}
						<p>
							{i18n.t('repositories.delete.cascadeGrants', {
								n: grantNames.length,
								names: grantNames.join(', ')
							})}
						</p>
					{/if}
				</div>
			{/if}

			{#if linkedBackups.length > 0}
				<div
					class="rounded-2xl border border-rose-200 bg-rose-50/70 px-4 py-3 text-xs text-rose-800 dark:border-rose-900/60 dark:bg-rose-950/30 dark:text-rose-300"
				>
					{i18n.t('repositories.delete.linkedBackups', {
						n: linkedBackups.length,
						names: linkedBackups.join(', ')
					})}
				</div>
			{/if}

			<label class="block text-xs text-muted-foreground" for="delete-repository-confirm">
				{i18n.t('repositories.delete.typePrefix')}
				<span class="rounded-full bg-muted px-2 py-0.5 font-mono font-semibold text-foreground">
					{repositoryName}
				</span>
				{i18n.t('repositories.delete.typeSuffix')}
			</label>
			<Input
				id="delete-repository-confirm"
				bind:value={typed}
				autocomplete="off"
				spellcheck={false}
				class="font-mono text-xs"
			/>

			{#if error}
				<Alert.Root variant="destructive">
					<Alert.Title>{i18n.t('repositories.delete.errorTitle')}</Alert.Title>
					<Alert.Description>{error}</Alert.Description>
				</Alert.Root>
			{/if}
		</div>

		<AlertDialog.Footer>
			<AlertDialog.Cancel variant="outline" disabled={busy}>
				{i18n.t('common.cancel')}
			</AlertDialog.Cancel>
			<Button
				variant="destructive"
				class="rounded-full bg-rose-600 text-white hover:bg-rose-700"
				disabled={confirmDisabled}
				title={linkedBackups.length > 0
					? i18n.t('repositories.delete.linkedBackupBlocked')
					: undefined}
				onclick={submitConfirm}
			>
				{busy ? i18n.t('repositories.delete.deleting') : i18n.t('repositories.delete.confirm')}
			</Button>
		</AlertDialog.Footer>
	</AlertDialog.Content>
</AlertDialog.Root>
