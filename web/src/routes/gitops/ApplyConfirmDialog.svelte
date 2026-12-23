<script lang="ts">
	import { untrack } from 'svelte';
	import * as Alert from '$lib/components/ui/alert';
	import { Button } from '$lib/components/ui/button';
	import { Checkbox } from '$lib/components/ui/checkbox';
	import * as Dialog from '$lib/components/ui/dialog';
	import { Input } from '$lib/components/ui/input';
	import { Label } from '$lib/components/ui/label';
	import { i18n } from '$lib/i18n/index.svelte';
	import {
		buildApplyRequest,
		evaluateApplyConfirmation,
		planDeleteItems,
		planItemKey,
		requiredRepoConfirmNames,
		shortCommitSha,
		type ApplyGitSyncRequest,
		type ApplyReason,
		type SyncPlan
	} from '$lib/syncs/flow';

	interface Props {
		open?: boolean;
		plan: SyncPlan | null;
		syncName: string;
		applying?: boolean;
		onApply: (request: ApplyGitSyncRequest) => Promise<{ ok: boolean; error?: string }>;
	}

	let {
		open = $bindable(false),
		plan,
		syncName,
		applying = false,
		onApply
	}: Props = $props();

	let checkedDeletes = $state<Record<string, boolean>>({});
	let fallbackConfirmDeletes = $state(false);
	let confirmRepoNames = $state<Record<string, string>>({});
	let submitting = $state(false);
	let error = $state<string | null>(null);
	let loadedKey = '';

	const deleteItems = $derived(planDeleteItems(plan));
	const requiredNames = $derived(requiredRepoConfirmNames(plan));
	const allDeletesChecked = $derived.by(() => {
		if (!plan?.has_deletes) return false;
		if (deleteItems.length === 0) return fallbackConfirmDeletes;
		return deleteItems.every((item) => Boolean(checkedDeletes[planItemKey(item)]));
	});
	const readiness = $derived(
		evaluateApplyConfirmation(plan, {
			confirmDeletes: allDeletesChecked,
			confirmRepoNames
		})
	);
	const busy = $derived(applying || submitting);
	const canApply = $derived(readiness.ready && !busy);

	$effect(() => {
		const isOpen = open;
		const key = isOpen && plan ? `${plan.sync_id}:${plan.commit_sha}` : '';
		if (key === untrack(() => loadedKey)) return;
		loadedKey = key;
		untrack(() => {
			checkedDeletes = {};
			fallbackConfirmDeletes = false;
			confirmRepoNames = {};
			error = null;
			submitting = false;
		});
	});

	function setDeleteChecked(key: string, checked: boolean): void {
		checkedDeletes = { ...checkedDeletes, [key]: checked };
		error = null;
	}

	function setRepoName(name: string, value: string): void {
		confirmRepoNames = { ...confirmRepoNames, [name]: value };
		error = null;
	}

	function reasonText(reason: ApplyReason): string {
		switch (reason.code) {
			case 'runPlan':
				return i18n.t('gitops.apply.reasons.runPlan');
			case 'conflicts':
				return i18n.t('gitops.apply.reasons.conflicts');
			case 'confirmDeletes':
				return i18n.t('gitops.apply.reasons.confirmDeletes');
			case 'missingRepoNames':
				return i18n.t('gitops.apply.reasons.missingRepoNames', {
					names: (reason.names ?? []).join(', ')
				});
			case 'unresolvedRepoWarnings':
				return i18n.t('gitops.apply.reasons.unresolvedRepoWarnings');
		}
	}

	async function submit(): Promise<void> {
		if (!plan || !canApply) return;
		submitting = true;
		error = null;
		try {
			const request = buildApplyRequest(plan, {
				confirmDeletes: allDeletesChecked,
				confirmRepoNames
			});
			const result = await onApply(request);
			if (result.ok) {
				open = false;
			} else {
				error = result.error ?? i18n.t('gitops.apply.errorTitle');
			}
		} finally {
			submitting = false;
		}
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content class="rounded-3xl sm:max-w-2xl">
		<Dialog.Header>
			<Dialog.Title class="text-lg font-semibold">
				{i18n.t('gitops.apply.title', { name: syncName })}
			</Dialog.Title>
			<Dialog.Description class="text-xs">
				{i18n.t('gitops.apply.description', {
					sha: shortCommitSha(plan?.commit_sha)
				})}
			</Dialog.Description>
		</Dialog.Header>

		<div class="space-y-4">
			{#if error}
				<Alert.Root variant="destructive" class="rounded-2xl">
					<Alert.Title>{i18n.t('gitops.apply.errorTitle')}</Alert.Title>
					<Alert.Description>{error}</Alert.Description>
				</Alert.Root>
			{/if}

			{#if plan?.has_conflicts || readiness.blockedByConflicts}
				<Alert.Root
					variant="destructive"
					class="rounded-2xl border-rose-200 bg-rose-50 text-rose-800 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-200"
				>
					<Alert.Title>{i18n.t('gitops.apply.conflictsTitle')}</Alert.Title>
					<Alert.Description class="text-inherit">
						{i18n.t('gitops.apply.conflictsDescription')}
					</Alert.Description>
				</Alert.Root>
			{/if}

			{#if plan?.has_deletes}
				<div
					class="space-y-3 rounded-2xl border border-rose-200 border-l-[3px] border-l-rose-500 bg-rose-50/90 px-4 py-3.5 dark:border-rose-900/60 dark:bg-rose-950/30"
				>
					<div>
						<p class="text-xs font-semibold text-rose-800 dark:text-rose-200">
							{i18n.t('gitops.apply.deleteTitle')}
						</p>
						<p class="mt-1 text-[11px] leading-relaxed text-rose-700 dark:text-rose-300">
							{i18n.t('gitops.apply.deleteDescription')}
						</p>
					</div>
					{#if deleteItems.length > 0}
						<div class="space-y-2">
							{#each deleteItems as item (planItemKey(item))}
								{@const key = planItemKey(item)}
								<label class="flex cursor-pointer items-center gap-2 font-mono text-xs">
									<Checkbox
										checked={Boolean(checkedDeletes[key])}
										aria-label={`${item.entity_type} / ${item.name}`}
										onCheckedChange={(checked) => setDeleteChecked(key, Boolean(checked))}
									/>
									<span>{item.entity_type} / {item.name}</span>
								</label>
							{/each}
						</div>
					{:else}
						<label class="flex cursor-pointer items-center gap-2 text-xs">
							<Checkbox
								checked={fallbackConfirmDeletes}
								onCheckedChange={(checked) => {
									fallbackConfirmDeletes = Boolean(checked);
									error = null;
								}}
							/>
							<span>{i18n.t('gitops.apply.deleteFallback')}</span>
						</label>
					{/if}
					{#if plan.has_deletes && !allDeletesChecked}
						<p class="text-[11px] font-medium text-rose-700 dark:text-rose-300">
							{i18n.t('gitops.apply.deleteRequired')}
						</p>
					{/if}
				</div>
			{/if}

			{#if plan?.has_repo_warnings || requiredNames.length > 0}
				<div
					class="space-y-3 rounded-2xl border border-amber-200 border-l-[3px] border-l-amber-500 bg-amber-50/90 px-4 py-3.5 dark:border-amber-900/60 dark:bg-amber-950/30"
				>
					<div>
						<p class="text-xs font-semibold text-amber-800 dark:text-amber-200">
							{i18n.t('gitops.apply.repoTitle')}
						</p>
						<p class="mt-1 text-[11px] leading-relaxed text-amber-700 dark:text-amber-300">
							{i18n.t('gitops.apply.repoDescription')}
						</p>
					</div>
					{#each requiredNames as repoName, index (repoName)}
						<div class="space-y-1.5">
							<Label for={`apply-confirm-repo-${index}`} class="text-[11px] font-medium">
								{i18n.t('gitops.apply.repoInputLabel', { name: repoName })}
							</Label>
							<Input
								id={`apply-confirm-repo-${index}`}
								name={`confirm_repo_${repoName}`}
								value={confirmRepoNames[repoName] ?? ''}
								oninput={(event) =>
									setRepoName(
										repoName,
										(event.currentTarget as HTMLInputElement | null)?.value ?? ''
									)}
								placeholder={i18n.t('gitops.apply.repoInputPlaceholder', { name: repoName })}
								autocomplete="off"
								spellcheck={false}
								class="font-mono"
							/>
							{#if readiness.missingRepoNames.includes(repoName)}
								<p class="px-1 text-[11px] text-amber-700 dark:text-amber-300">
									{i18n.t('gitops.apply.repoMismatch', { name: repoName })}
								</p>
							{/if}
						</div>
					{/each}
				</div>
			{/if}

			{#if readiness.unresolvedRepoWarnings}
				<div
					class="rounded-2xl border border-amber-200 bg-amber-50 px-4 py-3 text-xs text-amber-800 dark:border-amber-900/60 dark:bg-amber-950/40 dark:text-amber-200"
				>
					<p class="font-semibold">{i18n.t('gitops.apply.reasonsTitle')}</p>
					<p class="mt-1">{i18n.t('gitops.apply.unresolvedWarnings')}</p>
				</div>
			{/if}

			{#if !readiness.ready && readiness.reasonCodes.length > 0}
				<ul class="list-disc space-y-1 pl-5 text-[11px] text-muted-foreground">
					{#each readiness.reasonCodes as reason, index (`${reason.code}:${index}`)}
						<li>{reasonText(reason)}</li>
					{/each}
				</ul>
			{/if}
		</div>

		<Dialog.Footer>
			<Button
				type="button"
				variant="outline"
				class="rounded-full"
				disabled={busy}
				onclick={() => (open = false)}
			>
				{i18n.t('gitops.apply.cancel')}
			</Button>
			<Button type="button" class="rounded-full" disabled={!canApply} onclick={() => void submit()}>
				{busy ? i18n.t('gitops.apply.confirming') : i18n.t('gitops.apply.confirm')}
			</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
