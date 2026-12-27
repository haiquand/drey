<script lang="ts">
	import { onMount, onDestroy } from 'svelte';
	import { beforeNavigate, goto } from '$app/navigation';
	import { toast } from 'svelte-sonner';
	import AlertCircleIcon from '@lucide/svelte/icons/alert-circle';
	import CheckCircle2Icon from '@lucide/svelte/icons/check-circle-2';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import EyeIcon from '@lucide/svelte/icons/eye';
	import EyeOffIcon from '@lucide/svelte/icons/eye-off';
	import KeyIcon from '@lucide/svelte/icons/key';
	import Loader2Icon from '@lucide/svelte/icons/loader-2';
	import LockIcon from '@lucide/svelte/icons/lock';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import * as Alert from '$lib/components/ui/alert';
	import * as AlertDialog from '$lib/components/ui/alert-dialog';
	import * as Breadcrumb from '$lib/components/ui/breadcrumb';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import * as Card from '$lib/components/ui/card';
	import { Input } from '$lib/components/ui/input';
	import { Label } from '$lib/components/ui/label';
	import * as Select from '$lib/components/ui/select';
	import { Switch } from '$lib/components/ui/switch';
	import { copyTextToClipboard } from '$lib/components/clipboard';
	import { createRepositoriesApi } from '$lib/repositories/client';
	import {
		canDeleteRepository,
		cloneRepositoryDraft,
		defaultInitLocation,
		describeError,
		emptyRepositoryDraft,
		generateStrongPassword,
		isPathValidForOrigin,
		isRepositoryDraftDirty,
		locationHasEmbeddedCredentials,
		normalizeRepository,
		repositoryToCanonicalYaml,
		repositoryToDraft,
		toCreateRepositoryRequest,
		toUpdateRepositoryRequest,
		validateRepositoryDraft,
		type AgentGrantRef,
		type PathValidationState,
		type RepoBackupRef,
		type RepoToken,
		type Repository,
		type RepositoryDraft,
		type RepositoryOrigin,
		type RepositoryType
	} from '$lib/repositories/flow';
	import { gitManagedTitle, isGitManaged } from '$lib/syncs/flow';
	import { tokenizeYamlLine, yamlTokenClass } from '$lib/backups/v3/yaml';
	import { i18n } from '$lib/i18n/index.svelte';
	import { runtimeState } from '$lib/runtime-state.svelte';
	import GitOpsOnlyBadge from '$lib/components/GitOpsOnlyBadge.svelte';
	import GitOpsOnlyBanner from '$lib/components/GitOpsOnlyBanner.svelte';
	import { createLatestRequestGuard } from '$lib/async/latest-request';
	import DeleteRepositoryDialog from './DeleteRepositoryDialog.svelte';
	import { cn } from '$lib/utils';

	interface Props {
		mode: 'new' | 'config';
		repositoryId?: string;
	}

	let { mode, repositoryId = '' }: Props = $props();

	const api = createRepositoriesApi();
	const loadGuard = createLatestRequestGuard();
	const ORIGIN_OPTIONS: RepositoryOrigin[] = ['init', 'attach'];
	const VALIDATION_DEBOUNCE_MS = 400;

	let loading = $state(true);
	let loadError = $state<string | null>(null);
	let notFound = $state(false);
	let saving = $state(false);
	let localError = $state<string | null>(null);

	let repositories = $state<Repository[]>([]);
	let repository = $state<Repository | null>(null);
	let usedBy = $state<RepoBackupRef[]>([]);
	let defaultRepoDir = $state('');
	let draft = $state<RepositoryDraft>(emptyRepositoryDraft());
	let initial = $state<RepositoryDraft>(emptyRepositoryDraft());
	let nameTouched = false;

	let showRepoPwd = $state(false);
	let showConfirmPwd = $state(false);
	let showRestPwd = $state(false);

	let pathValidation = $state<PathValidationState>({ loading: false, error: false, result: null });
	let validationSeq = 0;
	let validationTimer: ReturnType<typeof setTimeout> | null = null;

	let deleteOpen = $state(false);
	let deleteBusy = $state(false);
	let deleteLoadingCascade = $state(false);
	let deleteError = $state<string | null>(null);
	let cascadeTokens = $state<RepoToken[]>([]);
	let cascadeGrants = $state<AgentGrantRef[]>([]);

	let allowLeave = false;
	let leaveDialogOpen = $state(false);
	let pendingUrl = $state<string | null>(null);

	const gitopsOnly = $derived(runtimeState.gitopsOnly);
	const gitops = $derived(mode === 'config' && repository ? isGitManaged(repository.managed_by) : false);
	const editable = $derived(!gitops && !gitopsOnly);
	const dirty = $derived(!gitopsOnly && isRepositoryDraftDirty(draft, initial));
	const validation = $derived(
		validateRepositoryDraft(draft, {
			mode,
			repositories,
			selfId: mode === 'config' ? repositoryId : null,
			path: pathValidation
		})
	);
	const canSave = $derived(validation.valid && !saving && editable);
	const yamlText = $derived(repositoryToCanonicalYaml(draft));
	const yamlLines = $derived(yamlText.replace(/\n$/, '').split('\n'));
	const title = $derived(
		mode === 'new'
			? i18n.t('repositories.new.title')
			: i18n.t('repositories.config.title', { name: repository?.name ?? '' })
	);
	const autoInitPath = $derived(
		mode === 'new' && draft.type === 'local' && draft.origin === 'init' && !draft.customPath
	);
	const localConfigLocked = $derived(mode === 'config' && draft.type === 'local');
	const locationDisabled = $derived(gitops || autoInitPath || localConfigLocked);
	const hintText = $derived(
		mode === 'new'
			? i18n.t(
					validation.hint === 'nameRequired'
						? 'repositories.config.action.nameRequired'
						: validation.hint === 'nameDuplicate'
							? 'repositories.config.action.nameDuplicate'
							: validation.hint === 'locationRequired'
								? 'repositories.config.action.locationRequired'
								: validation.hint === 'locationCredentials'
									? 'repositories.config.action.locationCredentials'
									: validation.hint === 'validating'
										? 'repositories.config.action.validating'
										: validation.hint === 'pathInvalid'
											? 'repositories.config.action.pathInvalid'
											: validation.hint === 'authIncomplete'
												? 'repositories.config.action.authIncomplete'
												: validation.hint === 'passwordRequired'
													? 'repositories.config.action.passwordRequired'
													: validation.hint === 'passwordMismatch'
														? 'repositories.config.action.passwordMismatch'
														: 'repositories.config.action.ready'
				)
			: i18n.t('repositories.config.action.unsaved')
	);

	beforeNavigate((navigation) => {
		if (allowLeave || !dirty) return;
		if (!navigation.to) return;
		navigation.cancel();
		pendingUrl = `${navigation.to.url.pathname}${navigation.to.url.search}${navigation.to.url.hash}`;
		leaveDialogOpen = true;
	});

	onMount(() => {
		void load();
	});

	onDestroy(() => {
		clearValidationTimer();
		validationSeq += 1;
	});

	async function load(): Promise<void> {
		loading = true;
		loadError = null;
		notFound = false;
		const { token } = loadGuard.next();
		try {
			await runtimeState.ensureLoaded();
			if (!loadGuard.isLatest(token)) return;
			if (runtimeState.gitopsOnly) return;
			const [repoList, repoDir] = await Promise.all([
				api.listRepositories(),
				api.getDefaultRepoDir()
			]);
			if (!loadGuard.isLatest(token)) return;
			repositories = repoList;
			defaultRepoDir = repoDir;
			if (mode === 'config') {
				let loaded: Repository;
				try {
					loaded = normalizeRepository(await api.getRepository(repositoryId));
				} catch {
					if (loadGuard.isLatest(token)) notFound = true;
					return;
				}
				if (!loadGuard.isLatest(token)) return;
				repository = loaded;
				draft = repositoryToDraft(loaded);
				initial = cloneRepositoryDraft(draft);
				nameTouched = true;
				usedBy = await api.listBackups(repositoryId);
			} else {
				repository = null;
				draft = emptyRepositoryDraft();
				if (repoDir) {
					draft.location = defaultInitLocation(repoDir, draft.name);
				}
				initial = cloneRepositoryDraft(draft);
				nameTouched = false;
			}
		} catch (caught) {
			if (loadGuard.isLatest(token)) loadError = describeError(caught);
		} finally {
			if (loadGuard.isLatest(token)) loading = false;
		}
	}

	function clearValidationTimer(): void {
		if (validationTimer !== null) {
			clearTimeout(validationTimer);
			validationTimer = null;
		}
	}

	function resetPathValidation(): void {
		clearValidationTimer();
		validationSeq += 1;
		pathValidation = { loading: false, error: false, result: null };
	}

	function schedulePathValidation(): void {
		if (mode !== 'new' || draft.type !== 'local' || gitops) return;
		clearValidationTimer();
		if (!draft.location.trim()) {
			resetPathValidation();
			return;
		}
		const seq = ++validationSeq;
		validationTimer = setTimeout(() => {
			validationTimer = null;
			if (seq !== validationSeq) return;
			void runPathValidation();
		}, VALIDATION_DEBOUNCE_MS);
	}

	async function runPathValidation(): Promise<void> {
		if (mode !== 'new' || draft.type !== 'local' || gitops) return;
		const trimmed = draft.location.trim();
		if (!trimmed) {
			resetPathValidation();
			return;
		}
		clearValidationTimer();
		const seq = ++validationSeq;
		pathValidation = { loading: true, error: false, result: null };
		try {
			const result = await api.validatePath({
				path: trimmed,
				origin: draft.origin,
				type: 'local'
			});
			if (seq !== validationSeq) return;
			pathValidation = { loading: false, error: false, result };
			if (
				draft.origin === 'attach' &&
				!nameTouched &&
				!draft.name.trim() &&
				result.suggested_name
			) {
				draft.name = result.suggested_name;
			}
		} catch {
			if (seq !== validationSeq) return;
			pathValidation = { loading: false, error: true, result: null };
		}
	}

	function computeAutoLocation(): string {
		return defaultInitLocation(defaultRepoDir, draft.name);
	}

	function handleNameInput(value: string): void {
		if (!editable) return;
		nameTouched = true;
		draft.name = value;
		if (autoInitPath) {
			draft.location = computeAutoLocation();
			resetPathValidation();
		}
	}

	function handleNameBlur(): void {
		if (mode === 'new' && draft.type === 'local' && draft.location.trim()) {
			void runPathValidation();
		}
	}

	function handleTypeChange(value: string | undefined): void {
		if (!editable || mode !== 'new') return;
		const next = value === 'rest' ? 'rest' : 'local';
		draft.type = next;
		draft.restAuthEnabled = next === 'rest' ? draft.restAuthEnabled : false;
		draft.restPassword = '';
		resetPathValidation();
		if (next === 'local') {
			draft.location = autoInitPath ? computeAutoLocation() : '';
		} else {
			draft.location = '';
		}
	}

	function handleOriginChange(origin: RepositoryOrigin): void {
		if (!editable || mode !== 'new') return;
		draft.origin = origin;
		if (origin !== 'init') {
			draft.copyChunkerParamsFrom = '';
		}
		resetPathValidation();
		if (draft.type === 'local') {
			draft.location = origin === 'init' && !draft.customPath ? computeAutoLocation() : '';
		}
	}

	function toggleCustomPath(checked: boolean): void {
		if (!editable || mode !== 'new') return;
		draft.customPath = checked;
		resetPathValidation();
		if (!checked && draft.type === 'local' && draft.origin === 'init') {
			draft.location = computeAutoLocation();
		}
	}

	function handleLocationInput(value: string): void {
		if (!editable || locationDisabled) return;
		draft.location = value;
		if (mode === 'new' && draft.type === 'local') {
			if (draft.origin === 'attach') schedulePathValidation();
			else resetPathValidation();
		}
	}

	function handleLocationBlur(): void {
		if (mode === 'new' && draft.type === 'local' && !locationDisabled) {
			void runPathValidation();
		}
	}

	function useGeneratedPassword(): void {
		if (!editable) return;
		const generated = generateStrongPassword(20);
		draft.password = generated;
		draft.confirmPassword = generated;
		showRepoPwd = true;
		showConfirmPwd = true;
		toast.success(i18n.t('repositories.toast.generatedPwd'));
	}

	async function copyPassword(): Promise<void> {
		if (!draft.password) return;
		if (await copyTextToClipboard(draft.password)) {
			toast.success(i18n.t('repositories.toast.copiedPwd'));
		} else {
			toast.error(i18n.t('repositories.toast.copyFailed'));
		}
	}

	async function copyYaml(): Promise<void> {
		if (await copyTextToClipboard(yamlText)) {
			toast.success(i18n.t('repositories.toast.copiedYaml'));
		} else {
			toast.error(i18n.t('repositories.toast.copyFailed'));
		}
	}

	function discardChanges(): void {
		draft = cloneRepositoryDraft(initial);
		showRepoPwd = false;
		showConfirmPwd = false;
		showRestPwd = false;
		localError = null;
		resetPathValidation();
	}

	function requestCancel(): void {
		const target =
			mode === 'new' ? '/repositories' : `/repositories/${encodeURIComponent(repositoryId)}`;
		if (dirty) {
			pendingUrl = target;
			leaveDialogOpen = true;
			return;
		}
		allowLeave = true;
		void goto(target);
	}

	function keepEditing(): void {
		leaveDialogOpen = false;
		pendingUrl = null;
	}

	function discardAndLeave(): void {
		leaveDialogOpen = false;
		allowLeave = true;
		const target = pendingUrl;
		pendingUrl = null;
		if (target) void goto(target);
	}

	async function save(): Promise<void> {
		if (!canSave) return;
		saving = true;
		localError = null;
		try {
			if (mode === 'new') {
				const created = await api.createRepository(toCreateRepositoryRequest(draft));
				toast.success(i18n.t('repositories.toast.created', { name: created.name }));
				allowLeave = true;
				await goto(`/repositories/${encodeURIComponent(created.id)}`);
			} else {
				const updated = await api.updateRepository(
					repositoryId,
					toUpdateRepositoryRequest(draft)
				);
				repository = normalizeRepository(updated);
				draft.password = '';
				draft.confirmPassword = '';
				draft.restPassword = '';
				initial = cloneRepositoryDraft(draft);
				toast.success(i18n.t('repositories.toast.saved'));
			}
		} catch (caught) {
			localError = describeError(caught);
			toast.error(localError);
		} finally {
			saving = false;
		}
	}

	async function openDeleteDialog(): Promise<void> {
		if (gitops || !canDeleteRepository(usedBy.length)) return;
		deleteError = null;
		deleteOpen = true;
		deleteLoadingCascade = true;
		try {
			const [tokens, grants] = await Promise.all([
				api.listTokens(repositoryId),
				api.listGrants(repositoryId)
			]);
			cascadeTokens = tokens;
			cascadeGrants = grants;
		} catch (caught) {
			deleteError = describeError(caught);
		} finally {
			deleteLoadingCascade = false;
		}
	}

	async function confirmDelete(): Promise<void> {
		if (deleteBusy) return;
		deleteBusy = true;
		deleteError = null;
		try {
			const name = repository?.name ?? draft.name;
			await api.deleteRepository(repositoryId);
			deleteOpen = false;
			toast.success(i18n.t('repositories.toast.deleted', { name }));
			allowLeave = true;
			await goto('/repositories');
		} catch (caught) {
			deleteError = describeError(caught);
		} finally {
			deleteBusy = false;
		}
	}

	const validationVariant = $derived(
		pathValidation.result &&
			(pathValidation.result.warning
				? 'warning'
				: isPathValidForOrigin(pathValidation.result, draft.origin)
					? 'success'
					: 'error')
	);
</script>

{#if loading}
	<div class="rounded-2xl border border-border bg-card p-10 text-center text-sm text-muted-foreground">
		{i18n.t('common.loading')}
	</div>
{:else if notFound}
	<div class="space-y-4">
		<Alert.Root variant="destructive">
			<Alert.Title>{i18n.t('repositories.detail.notFoundTitle')}</Alert.Title>
			<Alert.Description>{i18n.t('repositories.detail.notFoundDescription')}</Alert.Description>
		</Alert.Root>
		<Button variant="outline" href="/repositories">{i18n.t('repositories.detail.backToList')}</Button>
	</div>
{:else if gitopsOnly}
	<div class="space-y-6">
		<Breadcrumb.Root>
			<Breadcrumb.List>
				<Breadcrumb.Item>
					<Breadcrumb.Link href="/repositories" class="text-xs">
						{i18n.t('repositories.detail.breadcrumb')}
					</Breadcrumb.Link>
				</Breadcrumb.Item>
				<Breadcrumb.Separator />
				{#if mode === 'new'}
					<Breadcrumb.Item>
						<Breadcrumb.Page class="text-xs font-medium">
							{i18n.t('repositories.new.breadcrumb')}
						</Breadcrumb.Page>
					</Breadcrumb.Item>
				{:else}
					<Breadcrumb.Item>
						<Breadcrumb.Link
							href={`/repositories/${encodeURIComponent(repositoryId)}`}
							class="text-xs"
						>
							{repositoryId}
						</Breadcrumb.Link>
					</Breadcrumb.Item>
					<Breadcrumb.Separator />
					<Breadcrumb.Item>
						<Breadcrumb.Page class="text-xs font-medium">
							{i18n.t('repositories.detail.config')}
						</Breadcrumb.Page>
					</Breadcrumb.Item>
				{/if}
			</Breadcrumb.List>
		</Breadcrumb.Root>

		<div class="flex flex-wrap items-center gap-2.5">
			<h1 class="text-2xl font-semibold tracking-tight">
				{mode === 'new' ? i18n.t('repositories.new.title') : i18n.t('repositories.detail.config')}
			</h1>
			<GitOpsOnlyBadge />
		</div>

		<GitOpsOnlyBanner
			variant="page"
			backHref={mode === 'config'
				? `/repositories/${encodeURIComponent(repositoryId)}`
				: '/repositories'}
			backLabel={mode === 'config'
				? i18n.t('gitopsOnly.backToDetail')
				: i18n.t('gitopsOnly.backToList')}
		/>
	</div>
{:else if loadError}
	<Alert.Root variant="destructive">
		<Alert.Title>{i18n.t('repositories.editor.loadErrorTitle')}</Alert.Title>
		<Alert.Description>{loadError}</Alert.Description>
	</Alert.Root>
{:else}
	<div class="space-y-6">
		<Breadcrumb.Root>
			<Breadcrumb.List>
				<Breadcrumb.Item>
					<Breadcrumb.Link href="/repositories" class="text-xs">
						{i18n.t('repositories.detail.breadcrumb')}
					</Breadcrumb.Link>
				</Breadcrumb.Item>
				<Breadcrumb.Separator />
				{#if mode === 'new'}
					<Breadcrumb.Item>
						<Breadcrumb.Page class="text-xs font-medium">
							{i18n.t('repositories.new.breadcrumb')}
						</Breadcrumb.Page>
					</Breadcrumb.Item>
				{:else}
					<Breadcrumb.Item>
						<Breadcrumb.Link
							href={`/repositories/${encodeURIComponent(repositoryId)}`}
							class="text-xs"
						>
							{repository?.name ?? ''}
						</Breadcrumb.Link>
					</Breadcrumb.Item>
					<Breadcrumb.Separator />
					<Breadcrumb.Item>
						<Breadcrumb.Page class="text-xs font-medium">
							{i18n.t('repositories.detail.config')}
						</Breadcrumb.Page>
					</Breadcrumb.Item>
				{/if}
			</Breadcrumb.List>
		</Breadcrumb.Root>

		<div class="flex flex-wrap items-center gap-2.5">
			<h1 class="text-2xl font-semibold tracking-tight">{title}</h1>
			{#if gitops && repository}
				<Badge variant="secondary" title={gitManagedTitle(repository.managed_by)}>
					<LockIcon class="size-3" aria-hidden="true" />
					{i18n.t('repositories.badge.yaml')}
				</Badge>
			{/if}
		</div>

		{#if gitops}
			<div
				class="flex items-start gap-2.5 rounded-2xl border border-zinc-300 border-l-[3px] border-l-zinc-400 bg-zinc-100/80 px-5 py-3.5 text-xs text-zinc-700 dark:border-zinc-700 dark:border-l-zinc-500 dark:bg-zinc-900/60 dark:text-zinc-300"
			>
				<LockIcon class="mt-0.5 size-4 shrink-0 text-zinc-500" aria-hidden="true" />
				<div class="space-y-1">
					<span>{i18n.t('repositories.config.gitopsBanner')}</span>
					{#if draft.type === 'local'}
						<span class="block text-muted-foreground">
							{i18n.t('repositories.config.gitopsTokensNote')}
						</span>
					{/if}
				</div>
			</div>
		{/if}

		<div class="grid grid-cols-1 items-start gap-6 xl:grid-cols-[minmax(0,1fr)_390px]">
			<div class="min-w-0 space-y-5 pb-28">
				<!-- Basics -->
				<Card.Root>
					<Card.Header>
						<Card.Title class="text-sm">{i18n.t('repositories.config.basics.title')}</Card.Title>
					</Card.Header>
					<Card.Content class="space-y-5">
						<div class="grid grid-cols-1 gap-4 md:grid-cols-2">
							<div class="space-y-1.5">
								<Label for="repo-name-inp">
									{i18n.t('repositories.config.field.name')}
									<span class="text-rose-500" aria-hidden="true">*</span>
								</Label>
								<Input
									id="repo-name-inp"
									value={draft.name}
									oninput={(event) => handleNameInput(event.currentTarget.value)}
									onblur={handleNameBlur}
									placeholder={i18n.t('repositories.config.field.namePlaceholder')}
									autocomplete="off"
									disabled={!editable}
									class={cn(
										'font-mono text-xs',
										editable && validation.hint === 'nameDuplicate' && 'border-rose-500'
									)}
								/>
								{#if editable}
									<div
										class={cn(
											'flex items-center gap-1 px-2 text-[11px]',
											validation.hint === 'nameDuplicate' || validation.hint === 'nameRequired'
												? 'text-rose-600 dark:text-rose-400'
												: 'text-emerald-600 dark:text-emerald-400'
										)}
									>
										{#if validation.hint === 'nameDuplicate' || validation.hint === 'nameRequired'}
											<AlertCircleIcon class="size-3.5 shrink-0" aria-hidden="true" />
											<span>
												{validation.hint === 'nameRequired'
													? i18n.t('repositories.config.validation.nameRequired')
													: i18n.t('repositories.config.validation.nameDuplicate', {
															name: draft.name.trim()
														})}
											</span>
										{:else}
											<CheckCircle2Icon class="size-3.5 shrink-0" aria-hidden="true" />
											<span>{i18n.t('repositories.config.validation.nameAvailable')}</span>
										{/if}
									</div>
								{/if}
							</div>

							<div class="space-y-1.5">
								<div class="flex items-center justify-between">
									<Label for="repo-backend">{i18n.t('repositories.config.field.backend')}</Label>
									{#if mode === 'config'}
										<span class="inline-flex items-center gap-1 text-[10px] text-muted-foreground">
											<LockIcon class="size-2.5" aria-hidden="true" />
											{i18n.t('repositories.config.backendLocked')}
										</span>
									{/if}
								</div>
								<Select.Root
									type="single"
									value={draft.type}
									disabled={mode !== 'new' || !editable}
									onValueChange={(value) => handleTypeChange(value)}
								>
									<Select.Trigger
										id="repo-backend"
										class={cn('w-full', mode !== 'new' && 'opacity-65')}
										disabled={mode !== 'new' || !editable}
									>
										<span class="truncate text-xs font-medium">
											{draft.type === 'rest'
												? i18n.t('repositories.backend.rest')
												: i18n.t('repositories.backend.local')}
										</span>
									</Select.Trigger>
									<Select.Content>
										<Select.Item value="local" label={i18n.t('repositories.backend.local')}>
											{i18n.t('repositories.backend.local')}
										</Select.Item>
										<Select.Item value="rest" label={i18n.t('repositories.backend.rest')}>
											{i18n.t('repositories.backend.rest')}
										</Select.Item>
									</Select.Content>
								</Select.Root>
							</div>
						</div>

						{#if mode === 'new'}
							<div class="space-y-2">
								<Label>{i18n.t('repositories.config.field.initMode')}</Label>
								<div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
									{#each ORIGIN_OPTIONS as option (option)}
										{@const active = draft.origin === option}
										<button
											type="button"
											disabled={!editable}
											onclick={() => handleOriginChange(option)}
											class={cn(
												'rounded-2xl border p-3.5 text-left transition-all disabled:cursor-not-allowed disabled:opacity-60',
												active
													? 'border-primary bg-muted/50 ring-1 ring-primary'
													: 'border-border bg-card hover:bg-muted/30'
											)}
										>
											<div class="flex items-center justify-between">
												<span class="text-xs font-semibold">
													{i18n.t(
														option === 'init'
															? 'repositories.config.init.title'
															: 'repositories.config.attach.title'
													)}
												</span>
												<span
													class={cn(
														'flex size-4 items-center justify-center rounded-full border',
														active ? 'border-primary' : 'border-muted-foreground/40'
													)}
												>
													{#if active}<span class="size-2 rounded-full bg-primary"></span>{/if}
												</span>
											</div>
											<p class="mt-1 text-[11px] text-muted-foreground">
												{i18n.t(
													option === 'init'
														? 'repositories.config.init.description'
														: 'repositories.config.attach.description'
												)}
											</p>
										</button>
									{/each}
								</div>
							</div>
						{/if}

						{#if mode === 'new' && draft.origin === 'init' && repositories.length > 0}
							<div class="space-y-1.5" data-testid="repo-chunker-select-wrap">
								<Label for="repo-chunker-from">{i18n.t('repositories.config.chunker.label')}</Label>
								<Select.Root
									type="single"
									value={draft.copyChunkerParamsFrom || '__none__'}
									disabled={!editable}
									onValueChange={(value) => {
										if (!editable) return;
										draft.copyChunkerParamsFrom = value === '__none__' ? '' : value;
									}}
								>
									<Select.Trigger id="repo-chunker-from" class="w-full max-w-md rounded-full" disabled={!editable}>
										<span class="truncate font-mono text-xs">
											{draft.copyChunkerParamsFrom || i18n.t('repositories.config.chunker.none')}
										</span>
									</Select.Trigger>
									<Select.Content>
										<Select.Item value="__none__" label={i18n.t('repositories.config.chunker.none')}>
											{i18n.t('repositories.config.chunker.none')}
										</Select.Item>
										{#each repositories as candidate (candidate.id)}
											<Select.Item value={candidate.name} label={candidate.name}>
												<span class="font-mono text-xs">{candidate.name}</span>
											</Select.Item>
										{/each}
									</Select.Content>
								</Select.Root>
								<p class="px-1 text-[11px] text-muted-foreground">
									{i18n.t('repositories.config.chunker.hint')}
								</p>
							</div>
						{/if}
					</Card.Content>
				</Card.Root>

				<!-- Location & Connection -->
				<Card.Root>
					<Card.Header class="flex flex-row flex-wrap items-center justify-between gap-2">
						<Card.Title class="text-sm">
							{i18n.t('repositories.config.location.title')}
						</Card.Title>
						{#if mode === 'new' && draft.type === 'local' && draft.origin === 'init'}
							<div class="flex items-center gap-2">
								<Label for="repo-custom-path" class="text-xs font-medium">
									{i18n.t('repositories.config.customPath')}
								</Label>
								<Switch
									id="repo-custom-path"
									checked={draft.customPath}
									disabled={!editable}
									onCheckedChange={(checked) => toggleCustomPath(checked)}
								/>
							</div>
						{/if}
					</Card.Header>
					<Card.Content class="space-y-4">
						{#if mode === 'new' && draft.type === 'local' && draft.origin === 'init'}
							<p class="-mt-2 text-[11px] text-muted-foreground">
								{i18n.t('repositories.config.customPathHint')}
							</p>
						{/if}

						<div class="space-y-1.5">
							<div class="flex items-center justify-between">
								<Label for="repo-location-inp">
									{draft.type === 'rest'
										? i18n.t('repositories.config.field.restLocation')
										: i18n.t('repositories.config.field.localLocation')}
									<span class="text-rose-500" aria-hidden="true">*</span>
								</Label>
								{#if localConfigLocked}
									<span class="inline-flex items-center gap-1 text-[10px] text-muted-foreground">
										<LockIcon class="size-2.5" aria-hidden="true" />
										{i18n.t('repositories.config.locationLocked')}
									</span>
								{/if}
							</div>
							<Input
								id="repo-location-inp"
								value={draft.location}
								oninput={(event) => handleLocationInput(event.currentTarget.value)}
								onblur={handleLocationBlur}
								disabled={locationDisabled || !editable}
								placeholder={draft.type === 'rest'
									? i18n.t('repositories.config.field.restLocationPlaceholder')
									: autoInitPath
										? i18n.t('repositories.config.field.localLocationAuto')
										: i18n.t('repositories.config.field.localLocationPlaceholder')}
								autocomplete="off"
								spellcheck={false}
								class={cn(
									'font-mono text-xs',
									locationDisabled && 'cursor-not-allowed opacity-65'
								)}
							/>
							{#if draft.type === 'local'}
								<p class="text-[11px] text-muted-foreground">
									{localConfigLocked
										? i18n.t('repositories.config.hintLocalLocked')
										: draft.origin === 'init'
											? i18n.t('repositories.config.hintLocalInit', {
													dir: defaultRepoDir || '—'
												})
											: i18n.t('repositories.config.hintLocalAttach')}
								</p>
							{/if}

							{#if mode === 'new' && draft.type === 'local'}
								<div id="path-validation-root" class="pt-1.5">
									{#if pathValidation.loading}
										<div
											class="inline-flex items-center gap-2 rounded-full bg-muted px-3 py-1 text-[11px] text-muted-foreground"
										>
											<Loader2Icon class="size-3 animate-spin" aria-hidden="true" />
											<span>{i18n.t('repositories.config.validatingPath')}</span>
										</div>
									{:else if pathValidation.error}
										<Alert.Root variant="destructive">
											<Alert.Title>{i18n.t('repositories.config.pathFailedTitle')}</Alert.Title>
											<Alert.Description>
												{i18n.t('repositories.config.pathFailedMessage')}
											</Alert.Description>
										</Alert.Root>
									{:else if pathValidation.result}
										{@const result = pathValidation.result}
										<div
											class={cn(
												'space-y-1 rounded-2xl border px-4 py-3 text-xs',
												validationVariant === 'success' &&
													'border-emerald-200 bg-emerald-50/80 text-emerald-900 dark:border-emerald-900/70 dark:bg-emerald-950/35 dark:text-emerald-200',
												validationVariant === 'warning' &&
													'border-amber-200 bg-amber-50/80 text-amber-900 dark:border-amber-900/70 dark:bg-amber-950/35 dark:text-amber-200',
												validationVariant === 'error' &&
													'border-rose-200 bg-rose-50/80 text-rose-900 dark:border-rose-900/70 dark:bg-rose-950/35 dark:text-rose-200'
											)}
										>
											<div class="font-mono font-semibold">
												{i18n.t('repositories.config.pathStateTitle', {
													state: result.state.replaceAll('_', ' ')
												})}
											</div>
											<div class="opacity-90">{result.message}</div>
											{#if result.warning}
												<div class="font-medium">⚠ {result.warning}</div>
											{/if}
											{#if result.suggested_name}
												<div class="font-mono text-[11px] opacity-80">
													{i18n.t('repositories.config.suggestedName')}
													<strong>{result.suggested_name}</strong>
												</div>
											{/if}
										</div>
									{/if}
								</div>
							{/if}
						</div>

						{#if draft.type === 'rest'}
							<div class="space-y-4 border-t border-border pt-4">
								<div class="flex items-center justify-between">
									<span class="text-xs font-medium">
										{i18n.t('repositories.config.restAuthToggle')}
									</span>
									<Switch
										id="repo-rest-auth"
										aria-label={i18n.t('repositories.config.restAuthToggle')}
										checked={draft.restAuthEnabled}
										disabled={!editable}
										onCheckedChange={(checked) => {
											if (editable) draft.restAuthEnabled = checked;
										}}
									/>
								</div>
								{#if draft.restAuthEnabled}
									<div class="grid grid-cols-1 gap-4 md:grid-cols-2">
										<div class="space-y-1.5">
											<Label for="repo-rest-username">
												{i18n.t('repositories.config.field.restUsername')}
											</Label>
											<Input
												id="repo-rest-username"
												bind:value={draft.restUsername}
												disabled={!editable}
												placeholder="drey-sync"
												autocomplete="off"
												class="font-mono text-xs"
											/>
										</div>
										<div class="space-y-1.5">
											<Label for="repo-rest-password">
												{i18n.t('repositories.config.field.restPassword')}
											</Label>
											<div class="relative">
												<Input
													id="repo-rest-password"
													type={showRestPwd ? 'text' : 'password'}
													bind:value={draft.restPassword}
													disabled={!editable}
													placeholder={mode === 'new'
														? i18n.t('repositories.config.field.restPasswordPlaceholderNew')
														: i18n.t('repositories.config.field.passwordKeepPlaceholder')}
													autocomplete="new-password"
													class="pr-10 font-mono text-xs"
												/>
												{#if editable}
													<button
														type="button"
														class="absolute top-1/2 right-3 -translate-y-1/2 text-muted-foreground hover:text-foreground"
														aria-label={showRestPwd
															? i18n.t('repositories.config.hidePassword')
															: i18n.t('repositories.config.showPassword')}
														onclick={() => (showRestPwd = !showRestPwd)}
													>
														{#if showRestPwd}
															<EyeOffIcon class="size-4" aria-hidden="true" />
														{:else}
															<EyeIcon class="size-4" aria-hidden="true" />
														{/if}
													</button>
												{/if}
											</div>
										</div>
									</div>
								{/if}
								{#if locationHasEmbeddedCredentials(draft.location)}
									<p class="text-[11px] text-rose-600 dark:text-rose-400">
										{i18n.t('repositories.config.locationCredentialsHint')}
									</p>
								{/if}
							</div>
						{/if}
					</Card.Content>
				</Card.Root>

				<!-- Repository encryption password -->
				<Card.Root>
					<Card.Header>
						<Card.Title class="text-sm">{i18n.t('repositories.config.password.title')}</Card.Title>
					</Card.Header>
					<Card.Content class="space-y-4">
						<div class="max-w-lg space-y-4">
							<div class="space-y-1.5">
								<Label for="repo-password">
									{i18n.t('repositories.config.field.password')}
									{#if mode === 'new'}
										<span class="text-rose-500" aria-hidden="true">*</span>
									{/if}
								</Label>
								<div class="relative">
									<Input
										id="repo-password"
										type={showRepoPwd ? 'text' : 'password'}
										bind:value={draft.password}
										disabled={!editable}
										placeholder={mode === 'new'
											? i18n.t('repositories.config.field.passwordPlaceholderNew')
											: i18n.t('repositories.config.field.passwordKeepPlaceholder')}
										autocomplete="new-password"
										class="pr-10 font-mono text-xs"
									/>
									{#if editable}
										<button
											type="button"
											class="absolute top-1/2 right-3 -translate-y-1/2 text-muted-foreground hover:text-foreground"
											aria-label={showRepoPwd
												? i18n.t('repositories.config.hidePassword')
												: i18n.t('repositories.config.showPassword')}
											onclick={() => (showRepoPwd = !showRepoPwd)}
										>
											{#if showRepoPwd}
												<EyeOffIcon class="size-4" aria-hidden="true" />
											{:else}
												<EyeIcon class="size-4" aria-hidden="true" />
											{/if}
										</button>
									{/if}
								</div>
							</div>

							<div class="space-y-1.5">
								<Label for="repo-confirm-password">
									{i18n.t('repositories.config.field.confirmPassword')}
									{#if mode === 'new'}
										<span class="text-rose-500" aria-hidden="true">*</span>
									{/if}
								</Label>
								<div class="relative">
									<Input
										id="repo-confirm-password"
										type={showConfirmPwd ? 'text' : 'password'}
										bind:value={draft.confirmPassword}
										disabled={!editable}
										placeholder={mode === 'new'
											? i18n.t('repositories.config.field.confirmPasswordPlaceholder')
											: i18n.t('repositories.config.field.passwordKeepPlaceholder')}
										autocomplete="new-password"
										class="pr-10 font-mono text-xs"
									/>
									{#if editable}
										<button
											type="button"
											class="absolute top-1/2 right-3 -translate-y-1/2 text-muted-foreground hover:text-foreground"
											aria-label={showConfirmPwd
												? i18n.t('repositories.config.hidePassword')
												: i18n.t('repositories.config.showPassword')}
											onclick={() => (showConfirmPwd = !showConfirmPwd)}
										>
											{#if showConfirmPwd}
												<EyeOffIcon class="size-4" aria-hidden="true" />
											{:else}
												<EyeIcon class="size-4" aria-hidden="true" />
											{/if}
										</button>
									{/if}
								</div>
								{#if draft.confirmPassword && draft.password !== draft.confirmPassword}
									<p class="text-[11px] text-rose-600 dark:text-rose-400">
										{i18n.t('repositories.config.passwordMismatch')}
									</p>
								{/if}
							</div>

							{#if editable}
								<div class="flex flex-wrap items-center gap-2 pt-1">
									<Button type="button" variant="outline" size="sm" onclick={useGeneratedPassword}>
										<KeyIcon class="size-3.5" aria-hidden="true" />
										{i18n.t('repositories.config.generatePassword')}
									</Button>
									<Button
										type="button"
										variant="outline"
										size="sm"
										disabled={!draft.password}
										onclick={() => void copyPassword()}
									>
										<CopyIcon class="size-3.5" aria-hidden="true" />
										{i18n.t('repositories.config.copyPassword')}
									</Button>
								</div>
							{/if}
							<p class="text-[11px] text-muted-foreground">
								{i18n.t('repositories.config.passwordHint')}
							</p>
						</div>
					</Card.Content>
				</Card.Root>

				<!-- Danger Zone -->
				{#if mode === 'config' && !gitops}
					<div
						class="flex flex-col gap-4 rounded-2xl border border-rose-200 bg-rose-50/40 p-5 dark:border-rose-900/60 dark:bg-rose-950/20 sm:flex-row sm:items-center sm:justify-between"
					>
						<div class="space-y-1">
							<h2 class="text-sm font-semibold text-rose-700 dark:text-rose-400">
								{i18n.t('repositories.config.danger.title')}
							</h2>
							<p class="text-xs text-rose-700/80 dark:text-rose-300/80">
								{usedBy.length > 0
									? i18n.t('repositories.config.danger.used', { n: usedBy.length })
									: i18n.t('repositories.config.danger.safe')}
							</p>
							{#if usedBy.length > 0}
								<div class="flex flex-wrap gap-1.5 pt-1">
									{#each usedBy as backup (backup.id)}
										<a
											href={`/backups/${encodeURIComponent(backup.id)}`}
											class="rounded-full border border-rose-200 bg-card px-2 py-0.5 text-[11px] text-rose-700 dark:border-rose-800 dark:text-rose-300"
										>
											{backup.name}
										</a>
									{/each}
								</div>
							{/if}
						</div>
						<Button
							type="button"
							variant="destructive"
							class="shrink-0 rounded-full bg-rose-600 text-white hover:bg-rose-700"
							disabled={deleteBusy || usedBy.length > 0}
							title={usedBy.length > 0
								? i18n.t('repositories.config.danger.usedTip')
								: i18n.t('repositories.config.danger.delete')}
							onclick={() => void openDeleteDialog()}
						>
							<Trash2Icon class="size-3.5" aria-hidden="true" />
							{i18n.t('repositories.config.danger.delete')}
						</Button>
					</div>
				{/if}

				{#if localError}
					<Alert.Root variant="destructive">
						<Alert.Title>{i18n.t('repositories.config.errorTitle')}</Alert.Title>
						<Alert.Description>{localError}</Alert.Description>
					</Alert.Root>
				{/if}

				{#if !gitops && (mode === 'new' || dirty)}
					<div class="animate-pill-up sticky bottom-6 z-30 mx-auto max-w-[560px]">
						<div
							class="flex flex-wrap items-center justify-between gap-3 rounded-full border border-border bg-white/80 px-4 py-2.5 shadow-lg backdrop-blur-xl dark:bg-zinc-900/80"
						>
							<div class="flex min-w-0 items-center gap-2 text-xs font-medium">
								<span
									class={cn(
										'size-2 shrink-0 rounded-full',
										mode === 'new'
											? canSave
												? 'bg-emerald-500'
												: 'bg-muted-foreground/50'
											: 'animate-pulse bg-amber-500'
									)}
								></span>
								<span class="truncate">{hintText}</span>
							</div>
							<div class="flex shrink-0 items-center gap-1.5">
								{#if mode === 'new'}
									<Button
										type="button"
										variant="outline"
										size="sm"
										disabled={saving}
										onclick={requestCancel}
									>
										{i18n.t('common.cancel')}
									</Button>
									<Button type="button" size="sm" disabled={!canSave} onclick={() => void save()}>
										{saving
											? i18n.t('repositories.config.action.saving')
											: i18n.t('repositories.config.action.create')}
									</Button>
								{:else}
									<Button
										type="button"
										variant="outline"
										size="sm"
										disabled={saving}
										onclick={discardChanges}
									>
										{i18n.t('repositories.config.action.discard')}
									</Button>
									<Button type="button" size="sm" disabled={!canSave} onclick={() => void save()}>
										{saving
											? i18n.t('repositories.config.action.saving')
											: i18n.t('repositories.config.action.save')}
									</Button>
								{/if}
							</div>
						</div>
					</div>
				{/if}
			</div>

			<!-- Right sticky YAML preview -->
			<div class="min-w-0 xl:sticky xl:top-16 xl:w-[390px]">
				<div class="overflow-hidden rounded-2xl border border-border bg-card shadow-xs">
					<div class="flex items-center justify-between gap-2 border-b border-border bg-muted/40 px-4 py-3">
						<span class="text-xs font-semibold">{i18n.t('repositories.config.yaml.title')}</span>
						<Button type="button" size="sm" class="h-7 rounded-full px-3 text-[11px]" onclick={() => void copyYaml()}>
							<CopyIcon class="size-3" aria-hidden="true" />
							{i18n.t('repositories.config.yaml.copy')}
						</Button>
					</div>
					<pre
						class="overflow-x-auto bg-muted/20 p-4 font-mono text-xs leading-relaxed"
						aria-readonly="true"
					><code class="block min-w-max">{#each yamlLines as line, lineIndex (lineIndex)}<div>{#each tokenizeYamlLine(line) as token, tokenIndex (tokenIndex)}<span class={yamlTokenClass(token.kind)}>{token.text}</span>{/each}</div>{/each}</code></pre>
					<div class="border-t border-border px-4 py-2.5 text-[11px] text-muted-foreground">
						{i18n.t('repositories.config.yaml.maskNotice')}
					</div>
				</div>
			</div>
		</div>
	</div>

	<DeleteRepositoryDialog
		bind:open={deleteOpen}
		repositoryName={repository?.name ?? draft.name}
		tokens={cascadeTokens}
		grants={cascadeGrants}
		loadingCascade={deleteLoadingCascade}
		linkedBackups={usedBy.map((backup) => backup.name)}
		busy={deleteBusy}
		error={deleteError}
		onConfirm={confirmDelete}
	/>

	<AlertDialog.Root bind:open={leaveDialogOpen}>
		<AlertDialog.Content class="sm:max-w-md">
			<AlertDialog.Header>
				<AlertDialog.Title>{i18n.t('repositories.config.unsaved.title')}</AlertDialog.Title>
				<AlertDialog.Description>
					{i18n.t('repositories.config.unsaved.description')}
				</AlertDialog.Description>
			</AlertDialog.Header>
			<AlertDialog.Footer>
				<AlertDialog.Cancel variant="outline" onclick={keepEditing}>
					{i18n.t('repositories.config.unsaved.keepEditing')}
				</AlertDialog.Cancel>
				<Button
					type="button"
					variant="destructive"
					class="rounded-full bg-rose-600 text-white hover:bg-rose-700"
					onclick={discardAndLeave}
				>
					{i18n.t('repositories.config.unsaved.discardLeave')}
				</Button>
			</AlertDialog.Footer>
		</AlertDialog.Content>
	</AlertDialog.Root>
{/if}
