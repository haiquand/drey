<script lang="ts">
	import { onMount } from 'svelte';
	import { toast } from 'svelte-sonner';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import KeyIcon from '@lucide/svelte/icons/key';
	import Loader2Icon from '@lucide/svelte/icons/loader-2';
	import LockIcon from '@lucide/svelte/icons/lock';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import XIcon from '@lucide/svelte/icons/x';
	import * as Alert from '$lib/components/ui/alert';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import * as Card from '$lib/components/ui/card';
	import { Input } from '$lib/components/ui/input';
	import { Skeleton } from '$lib/components/ui/skeleton';
	import * as Table from '$lib/components/ui/table';
	import { i18n } from '$lib/i18n/index.svelte';
	import { formatExact, formatExactTooltip, formatRelativeTime } from '$lib/backups/v3/format';
	import { createRepositoriesApi } from '$lib/repositories/client';
	import {
		activeTokens,
		describeError,
		resticCliSnippet,
		sanitizeToken,
		tokenMasked,
		type RepoToken,
		type Repository,
		type RepositoryApi
	} from '$lib/repositories/flow';
	import { gitManagedTitle, isGitManaged } from '$lib/syncs/flow';
	import RevokeTokenDialog from './RevokeTokenDialog.svelte';
	import { cn } from '$lib/utils';

	interface Props {
		repository: Repository;
		api?: RepositoryApi;
	}

	let { repository, api = createRepositoriesApi() }: Props = $props();

	let loading = $state(true);
	let error = $state<string | null>(null);
	let tokens = $state<RepoToken[]>([]);

	let formOpen = $state(false);
	let label = $state('');
	let formError = $state<string | null>(null);
	let creating = $state(false);

	let revealed = $state<{ name: string; plaintext: string } | null>(null);
	let copiedToken = $state(false);

	let revokeOpen = $state(false);
	let revokeTarget = $state<RepoToken | null>(null);
	let revoking = $state(false);
	let revokeError = $state<string | null>(null);

	let now = $state(Date.now());
	let loadedRepoId = '';

	const gitops = $derived(isGitManaged(repository.managed_by));
	const active = $derived(activeTokens(tokens));
	const isLocal = $derived(repository.type === 'local');
	const lastActiveRevoke = $derived(
		Boolean(revokeTarget) && active.length === 1 && active[0]?.id === revokeTarget?.id
	);
	const repositoryName = $derived(repository.name);

	$effect(() => {
		const id = repository.id;
		if (id === loadedRepoId) return;
		loadedRepoId = id;
		void loadTokens();
	});

	onMount(() => {
		const timer = setInterval(() => {
			now = Date.now();
		}, 30_000);
		return () => clearInterval(timer);
	});

	async function loadTokens(): Promise<void> {
		loading = true;
		error = null;
		try {
			const list = await api.listTokens(repository.id);
			tokens = list.map(sanitizeToken);
		} catch (caught) {
			error = describeError(caught);
		} finally {
			loading = false;
		}
	}

	function openForm(): void {
		formOpen = true;
		label = '';
		formError = null;
		revealed = null;
	}

	function cancelForm(): void {
		formOpen = false;
		label = '';
		formError = null;
	}

	async function submitToken(event?: SubmitEvent): Promise<void> {
		event?.preventDefault();
		const name = label.trim();
		if (!name) {
			formError = i18n.t('repositories.tokens.form.required');
			return;
		}
		creating = true;
		formError = null;
		try {
			const created = await api.createToken(repository.id, { name });
			const safe = sanitizeToken(created.token);
			tokens = [safe, ...tokens.filter((token) => token.id !== safe.id)];
			revealed = { name: safe.name, plaintext: created.plaintext };
			copiedToken = false;
			formOpen = false;
			label = '';
			toast.success(i18n.t('repositories.toast.tokenCreated', { name: safe.name }));
		} catch (caught) {
			formError = describeError(caught);
		} finally {
			creating = false;
		}
	}

	function requestRevoke(token: RepoToken): void {
		revokeError = null;
		revokeTarget = token;
		revokeOpen = true;
	}

	async function confirmRevoke(): Promise<void> {
		if (!revokeTarget) return;
		revoking = true;
		revokeError = null;
		try {
			const name = revokeTarget.name;
			await api.revokeToken(repository.id, revokeTarget.id);
			const revokedAt = new Date().toISOString();
			tokens = tokens.map((token) =>
				token.id === revokeTarget?.id ? { ...sanitizeToken(token), revoked_at: revokedAt } : token
			);
			revokeTarget = null;
			revokeOpen = false;
			toast.success(i18n.t('repositories.toast.tokenRevoked', { name }));
		} catch (caught) {
			revokeError = describeError(caught);
		} finally {
			revoking = false;
		}
	}

	async function copyText(text: string, successKey: string): Promise<void> {
		try {
			if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
				await navigator.clipboard.writeText(text);
			} else if (typeof document !== 'undefined') {
				const area = document.createElement('textarea');
				area.value = text;
				area.style.position = 'fixed';
				area.style.opacity = '0';
				document.body.appendChild(area);
				area.select();
				document.execCommand('copy');
				area.remove();
			}
			toast.success(i18n.t(successKey as Parameters<typeof i18n.t>[0]));
		} catch {
			toast.error(i18n.t('repositories.toast.copyFailed'));
		}
	}

	async function copyToken(): Promise<void> {
		if (!revealed) return;
		await copyText(revealed.plaintext, 'repositories.toast.copiedToken');
		copiedToken = true;
	}

	function snippetFor(name: string, plaintext: string): string {
		const origin = typeof window !== 'undefined' ? window.location.origin : '';
		return resticCliSnippet(repositoryName, plaintext, origin);
	}

	function lastUsedLabel(token: RepoToken): string {
		if (!token.last_used_at) return i18n.t('repositories.tokens.never');
		return formatRelativeTime(token.last_used_at, now, i18n.locale);
	}
</script>

{#if isLocal}
	<Card.Root class="gap-0 overflow-hidden py-0 shadow-xs">
		<div class="flex flex-wrap items-center justify-between gap-3 border-b border-border px-5 py-4">
			<div class="flex flex-wrap items-center gap-2.5">
				<div class="flex items-center gap-2">
					<KeyIcon class="size-4 text-muted-foreground" aria-hidden="true" />
					<h2 class="text-sm font-semibold">{i18n.t('repositories.tokens.title')}</h2>
				</div>
				<span
					class={cn(
						'rounded-full border px-2.5 py-0.5 font-mono text-[11px]',
						active.length > 0
							? 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800 dark:bg-emerald-950/50 dark:text-emerald-400'
							: 'border-border bg-muted text-muted-foreground'
					)}
				>
					{active.length > 0
						? i18n.t('repositories.tokens.restActive', { n: active.length })
						: i18n.t('repositories.tokens.restClosed')}
				</span>
			</div>
			<Button size="sm" onclick={openForm} disabled={creating}>
				<PlusIcon class="size-3.5" aria-hidden="true" />
				{i18n.t('repositories.tokens.create')}
			</Button>
		</div>

		{#if gitops}
			<div
				class="flex items-center gap-2 border-b border-border bg-muted/50 px-5 py-2.5 text-xs text-muted-foreground"
			>
				<LockIcon class="size-3.5 shrink-0" aria-hidden="true" />
				<span title={gitManagedTitle(repository.managed_by)}>
					{i18n.t('repositories.tokens.gitopsNote')}
				</span>
			</div>
		{/if}

		{#if formOpen && !revealed}
			<form
				class="space-y-4 border-b border-border bg-muted/20 p-5"
				onsubmit={(event) => void submitToken(event)}
			>
				<h3 class="text-xs font-semibold">{i18n.t('repositories.tokens.form.title')}</h3>
				<div class="max-w-md space-y-1.5">
					<label class="block text-xs font-medium" for="inline-token-label">
						{i18n.t('repositories.tokens.form.label')}
						<span class="text-rose-500" aria-hidden="true">*</span>
					</label>
					<Input
						id="inline-token-label"
						bind:value={label}
						placeholder={i18n.t('repositories.tokens.form.placeholder')}
						autocomplete="off"
						class={cn('font-mono text-xs', formError && 'border-rose-500')}
					/>
					{#if formError}
						<p class="text-[11px] text-rose-600 dark:text-rose-400">{formError}</p>
					{/if}
				</div>
				<div class="flex flex-wrap items-center gap-2 text-xs">
					<span class="text-muted-foreground">{i18n.t('repositories.tokens.form.scope')}:</span>
					<Badge variant="outline" class="border-amber-200 bg-amber-50 font-mono text-amber-800 dark:border-amber-800 dark:bg-amber-950/50 dark:text-amber-300">
						append-only
					</Badge>
					<span class="text-muted-foreground">{i18n.t('repositories.tokens.form.scopeExplain')}</span>
				</div>
				<div class="flex items-center gap-2">
					<Button type="button" variant="outline" size="sm" disabled={creating} onclick={cancelForm}>
						{i18n.t('common.cancel')}
					</Button>
					<Button type="submit" size="sm" disabled={creating}>
						{creating
							? i18n.t('repositories.tokens.form.creating')
							: i18n.t('repositories.tokens.create')}
					</Button>
				</div>
			</form>
		{/if}

		{#if revealed}
			<div class="border-b border-border p-5">
				<div
					class="space-y-4 rounded-2xl border border-amber-300 border-l-[3px] border-l-amber-500 bg-amber-50/80 p-5 dark:border-amber-800 dark:bg-amber-950/35"
				>
					<div class="space-y-1">
						<div class="text-sm font-semibold text-amber-950 dark:text-amber-200">
							{revealed.name}
						</div>
						<p class="text-xs font-medium text-amber-900/90 dark:text-amber-300/90">
							{i18n.t('repositories.tokens.reveal.warning')}
						</p>
					</div>
					<div class="flex flex-col gap-2 sm:flex-row sm:items-center">
						<code
							class="flex-1 select-all break-all rounded-full border border-amber-300 bg-card px-4 py-2 font-mono text-xs dark:border-amber-800"
						>
							{revealed.plaintext}
						</code>
						<Button size="sm" class="shrink-0" onclick={() => void copyToken()}>
							<CopyIcon class="size-3.5" aria-hidden="true" />
							{copiedToken
								? i18n.t('common.copied')
								: i18n.t('repositories.tokens.reveal.copyToken')}
						</Button>
					</div>
					<div class="space-y-2 border-t border-amber-200/80 pt-2 dark:border-amber-800/60">
						<div class="flex items-center justify-between gap-2">
							<span class="text-xs font-semibold text-amber-950 dark:text-amber-200">
								{i18n.t('repositories.tokens.reveal.snippetTitle')}
							</span>
							<Button
								variant="outline"
								size="xs"
								onclick={() =>
									void copyText(
										snippetFor(revealed?.name ?? '', revealed?.plaintext ?? ''),
										'repositories.toast.copiedSnippet'
									)}
							>
								<CopyIcon class="size-3" aria-hidden="true" />
								{i18n.t('repositories.tokens.reveal.copySnippet')}
							</Button>
						</div>
						<pre
							class="select-all overflow-x-auto rounded-2xl bg-zinc-950 p-4 font-mono text-[11px] leading-relaxed text-zinc-100">{snippetFor(
								revealed.name,
								revealed.plaintext
							)}</pre>
						<p class="text-[11px] text-amber-900/80 dark:text-amber-300/80">
							{i18n.t('repositories.tokens.reveal.passwordNote')}
						</p>
					</div>
					<div class="flex justify-end">
						<Button
							variant="secondary"
							size="sm"
							class="bg-amber-600 text-white hover:bg-amber-700"
							onclick={() => {
								revealed = null;
								copiedToken = false;
							}}
						>
							{i18n.t('repositories.tokens.reveal.close')}
						</Button>
					</div>
				</div>
			</div>
		{/if}

		{#if error}
			<div class="p-5">
				<Alert.Root variant="destructive">
					<Alert.Title>{i18n.t('repositories.tokens.errorTitle')}</Alert.Title>
					<Alert.Description>{error}</Alert.Description>
				</Alert.Root>
			</div>
		{:else if loading}
			<div class="space-y-2 p-5">
				<Skeleton class="h-4 w-2/3 rounded-full" />
				<Skeleton class="h-4 w-1/2 rounded-full" />
			</div>
		{:else if active.length === 0}
			<div class="px-5 py-8 text-center text-xs text-muted-foreground">
				{i18n.t('repositories.tokens.empty', { name: repository.name })}
			</div>
		{:else}
			<div class="overflow-x-auto">
				<Table.Root>
					<Table.Header>
						<Table.Row class="bg-muted/50 text-[11px] uppercase tracking-wider">
							<Table.Head class="pl-5">{i18n.t('repositories.tokens.colName')}</Table.Head>
							<Table.Head>{i18n.t('repositories.tokens.colMasked')}</Table.Head>
							<Table.Head>{i18n.t('repositories.tokens.colCreated')}</Table.Head>
							<Table.Head>{i18n.t('repositories.tokens.colLastUsed')}</Table.Head>
							<Table.Head class="pr-5 text-right">
								{i18n.t('repositories.tokens.colRevoke')}
							</Table.Head>
						</Table.Row>
					</Table.Header>
					<Table.Body class="text-xs">
						{#each active as token (token.id)}
							<Table.Row class="hover:bg-muted/30">
								<Table.Cell class="pl-5">
									<div class="flex items-center gap-2">
										<span class="text-sm font-medium">{token.name}</span>
										<Badge variant="secondary" class="font-mono text-[10px]">
											append-only
										</Badge>
									</div>
								</Table.Cell>
								<Table.Cell class="whitespace-nowrap font-mono text-muted-foreground">
									{tokenMasked(token)}
								</Table.Cell>
								<Table.Cell class="whitespace-nowrap font-mono tabular-nums text-muted-foreground">
									{formatExact(token.created_at, i18n.locale)}
								</Table.Cell>
								<Table.Cell
									class="whitespace-nowrap tabular-nums text-muted-foreground"
									title={token.last_used_at
										? formatExactTooltip(token.last_used_at, i18n.locale)
										: ''}
								>
									{lastUsedLabel(token)}
								</Table.Cell>
								<Table.Cell class="pr-5 text-right">
									<Button
										variant="outline"
										size="xs"
										class="border-rose-300 text-rose-600 hover:bg-rose-50 dark:border-rose-800 dark:text-rose-400 dark:hover:bg-rose-950/40"
										onclick={() => requestRevoke(token)}
									>
										{i18n.t('repositories.tokens.revoke')}
									</Button>
								</Table.Cell>
							</Table.Row>
						{/each}
					</Table.Body>
				</Table.Root>
			</div>
		{/if}
	</Card.Root>

	<RevokeTokenDialog
		bind:open={revokeOpen}
		token={revokeTarget}
		repositoryName={repository.name}
		isLastActive={lastActiveRevoke}
		busy={revoking}
		error={revokeError}
		onConfirm={confirmRevoke}
	/>
{/if}
