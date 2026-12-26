<script lang="ts">
	import { untrack } from 'svelte';
	import * as Alert from '$lib/components/ui/alert';
	import { Button } from '$lib/components/ui/button';
	import * as Dialog from '$lib/components/ui/dialog';
	import { CodeBlock } from '$lib/components/ui/code-block';
	import { Input } from '$lib/components/ui/input';
	import { Label } from '$lib/components/ui/label';
	import { Textarea } from '$lib/components/ui/textarea';
	import { semanticAlertClass } from '$lib/semantic-alert';
	import { createLatestRequestGuard } from '$lib/async/latest-request';
	import { createHookYamlApi } from '$lib/yaml/client';
	import {
		HOOK_YAML_META,
		applyDeclarativeYaml,
		bundleYamlTemplate,
		confirmationsSatisfied,
		describeApply,
		describeError,
		describePlan,
		formatHookYaml,
		hookSecretNotice,
		hookYamlTemplate,
		importHookYamlDocument,
		planDeclarativeYaml,
		planRequiresConfirmation,
		requiredRepoNamesFromPlan,
		updateHookYamlDocument,
		type HookYamlApi,
		type ImportScope,
		type NonEmptyDirectoryWarning,
		type YamlDialogMode,
		type YamlPlanResponse
	} from '$lib/yaml/flow';

	interface Props {
		open?: boolean;
		mode: YamlDialogMode;
		entityId?: string | null;
		entityName?: string | null;
		api?: HookYamlApi;
		onSaved?: () => Promise<void> | void;
	}

	let {
		open = $bindable(false),
		mode,
		entityId = null,
		entityName = null,
		api: injectedApi,
		onSaved
	}: Props = $props();

	const defaultApi = createHookYamlApi();
	const yamlApi = $derived(injectedApi ?? defaultApi);
	const meta = HOOK_YAML_META;
	const secretNotice = hookSecretNotice();

	const loadGuard = createLatestRequestGuard();
	const formatGuard = createLatestRequestGuard();
	const planGuard = createLatestRequestGuard();
	const saveGuard = createLatestRequestGuard();
	const stateGuard = createLatestRequestGuard();

	let lastKey = '';
	let documentKey = '';
	let activeMode = $state<YamlDialogMode>('view');
	let importScope = $state<ImportScope>('entity');
	let yaml = $state('');
	let plan = $state<YamlPlanResponse | null>(null);
	let warning = $state<NonEmptyDirectoryWarning | null>(null);
	let confirmations = $state<Record<string, string>>({});
	let localError = $state<string | null>(null);
	let formatNotice = $state<string | null>(null);
	let successNotice = $state<string | null>(null);
	let loading = $state(false);
	let formatting = $state(false);
	let planning = $state(false);
	let saving = $state(false);
	let allowInitNonemptyDir = $state<boolean | null>(null);

	const BLOCKING_CONFIRMATION_FALLBACK =
		'Non-empty directory requires explicit repository name confirmation.';
	const busy = $derived(loading || formatting || planning || saving);
	const warningRequiresConfirmation = $derived(Boolean(warning?.requiresConfirmation));
	const blockingWarningMessages = $derived.by(() => {
		if (!warning || !warning.requiresConfirmation) return [] as string[];
		const items = warning.items ?? [];
		if (items.length === 0) return warning.message ? [warning.message] : [];
		return [
			...new Set(
				items
					.filter((item) => Boolean(item.requires_confirmation))
					.map((item) => item.message.trim())
					.filter(Boolean)
			)
		];
	});
	const nonBlockingWarningMessages = $derived.by(() => {
		if (!warning) return [] as string[];
		const items = warning.items ?? [];
		if (items.length > 0) {
			return [
				...new Set(
					items
						.filter((item) => !item.requires_confirmation)
						.map((item) => item.message.trim())
						.filter(Boolean)
				)
			];
		}
		return !warning.requiresConfirmation && warning.message ? [warning.message] : [];
	});
	const confirmationReady = $derived(
		!warning ||
			!warning.requiresConfirmation ||
			warning.repoNames.length === 0 ||
			confirmationsSatisfied(warning.repoNames, confirmations)
	);
	const dialogTitle = $derived(
		activeMode === 'view'
			? `View ${meta.title} YAML`
			: activeMode === 'edit'
				? `Edit ${meta.title} YAML`
				: `Import ${meta.title} YAML`
	);
	const dialogDescription = $derived(
		activeMode === 'view'
			? 'Read-only canonical YAML rendered by the control plane. Passwords and hook secrets are never exported.'
			: activeMode === 'edit'
				? `Edit the canonical ${meta.label} YAML directly. Saving replaces the stored definition.`
				: 'Create one entity from YAML, or plan and apply a multi-entity Bundle YAML document.'
	);

	$effect(() => {
		const isOpen = open;
		const requestedMode = mode;
		const targetId = entityId ?? '';
		if (!isOpen) {
			untrack(() => {
				lastKey = '';
				documentKey = '';
				loading = false;
				formatting = false;
				planning = false;
				saving = false;
				localError = null;
				formatNotice = null;
				successNotice = null;
				warning = null;
				confirmations = {};
				plan = null;
				allowInitNonemptyDir = null;
				loadGuard.reset();
				formatGuard.reset();
				planGuard.reset();
				saveGuard.reset();
				stateGuard.reset();
			});
			return;
		}
		const key = `${requestedMode}:${targetId}:${entityName ?? ''}`;
		if (key === untrack(() => lastKey)) return;
		lastKey = key;
		untrack(() => {
			prepareMode(requestedMode);
			void loadAllowInitFlag();
		});
	});

	function prepareMode(next: YamlDialogMode): void {
		activeMode = next;
		documentKey = `${next}:${entityId ?? ''}:${entityName ?? ''}`;
		localError = null;
		formatNotice = null;
		successNotice = null;
		warning = null;
		confirmations = {};
		plan = null;
		formatting = false;
		planning = false;
		saving = false;
		loadGuard.reset();
		formatGuard.reset();
		planGuard.reset();
		saveGuard.reset();
		if (next === 'view' || next === 'edit') {
			loading = false;
			yaml = '';
			if (entityId) {
				void loadDocument(entityId, documentKey);
			} else {
				localError =
					next === 'edit'
						? 'Select an entity before editing YAML.'
						: 'Select an entity to view YAML.';
			}
		} else {
			loading = false;
			importScope = 'entity';
			yaml = hookYamlTemplate();
		}
	}

	async function loadAllowInitFlag(): Promise<void> {
		const loader = yamlApi.getAllowInitNonemptyDir;
		if (!loader) return;
		const { token } = stateGuard.next();
		try {
			const enabled = await loader.call(yamlApi);
			if (!open || !stateGuard.isLatest(token)) return;
			allowInitNonemptyDir = enabled;
		} catch {
			if (open && stateGuard.isLatest(token)) allowInitNonemptyDir = null;
		}
	}

	async function loadDocument(id: string, requestKey: string): Promise<void> {
		loading = true;
		localError = null;
		yaml = '';
		const { token } = loadGuard.next();
		try {
			const loaded = await yamlApi.getHookYaml(id);
			if (!open || !loadGuard.isLatest(token) || documentKey !== requestKey) return;
			yaml = loaded;
		} catch (error) {
			if (!open || !loadGuard.isLatest(token) || documentKey !== requestKey) return;
			yaml = '';
			localError = describeError(error);
		} finally {
			if (loadGuard.isLatest(token) && open && documentKey === requestKey) loading = false;
		}
	}

	function switchToEdit(): void {
		if (busy || !entityId) return;
		prepareMode('edit');
	}

	function handleYamlInput(): void {
		if (warning) {
			warning = null;
			confirmations = {};
		}
		plan = null;
		if (localError) localError = null;
		if (formatNotice) formatNotice = null;
		if (successNotice) successNotice = null;
	}

	function handleScopeChange(): void {
		if (busy) return;
		yaml = importScope === 'bundle' ? bundleYamlTemplate() : hookYamlTemplate();
		localError = null;
		formatNotice = null;
		successNotice = null;
		plan = null;
		applyWarning(null);
	}

	function applyWarning(next: NonEmptyDirectoryWarning | null): void {
		if (!next) {
			warning = null;
			confirmations = {};
			return;
		}
		const preserved: Record<string, string> = {};
		for (const name of next.repoNames) {
			if (confirmations[name] !== undefined) preserved[name] = confirmations[name];
		}
		warning = next;
		confirmations = preserved;
	}

	function handleConfirmInput(repoName: string, event: Event): void {
		const value = (event.currentTarget as HTMLInputElement).value;
		confirmations = { ...confirmations, [repoName]: value };
	}

	function useTemplate(): void {
		if (busy) return;
		yaml =
			activeMode === 'import' && importScope === 'bundle'
				? bundleYamlTemplate()
				: hookYamlTemplate();
		localError = null;
		formatNotice = null;
		successNotice = null;
		plan = null;
		applyWarning(null);
	}

	async function loadFile(event: Event): Promise<void> {
		const input = event.currentTarget as HTMLInputElement;
		const file = input.files?.[0];
		if (!file) return;
		try {
			yaml = await file.text();
			localError = null;
			formatNotice = null;
			successNotice = null;
			plan = null;
			applyWarning(null);
		} catch (readError) {
			localError = readError instanceof Error ? readError.message : 'Could not read the file.';
		}
		input.value = '';
	}

	async function formatYaml(): Promise<void> {
		if (loading || formatting || planning || saving) return;
		if (yaml.trim() === '') {
			localError = 'Paste a YAML document first.';
			formatNotice = null;
			return;
		}
		const submitted = yaml;
		formatting = true;
		localError = null;
		formatNotice = null;
		const { token } = formatGuard.next();
		try {
			const formatted = await formatHookYaml(yamlApi, submitted);
			if (!formatGuard.isLatest(token) || !open || yaml !== submitted) return;
			yaml = formatted;
			formatNotice = 'YAML is valid and formatted.';
			if (warning) applyWarning(null);
		} catch (formatError) {
			if (!formatGuard.isLatest(token) || !open || yaml !== submitted) return;
			localError = describeError(formatError);
		} finally {
			if (formatGuard.isLatest(token)) formatting = false;
		}
	}

	async function planBundle(): Promise<YamlPlanResponse | null> {
		if (loading || formatting || planning || saving) return null;
		if (yaml.trim() === '') {
			localError = 'Paste a YAML document first.';
			formatNotice = null;
			return null;
		}
		const submitted = yaml;
		planning = true;
		localError = null;
		formatNotice = null;
		const { token } = planGuard.next();
		try {
			const result = await planDeclarativeYaml(yamlApi, submitted);
			if (!planGuard.isLatest(token) || !open || yaml !== submitted) return null;
			if (!result.ok) {
				plan = null;
				if (result.warning) {
					applyWarning(result.warning);
					localError = null;
					successNotice = null;
				} else {
					applyWarning(null);
					localError = result.error;
					successNotice = null;
				}
				return null;
			}
			plan = result.plan;
			applyWarning(result.warning);
			localError = null;
			successNotice = describePlan(result.plan);
			return result.plan;
		} finally {
			if (planGuard.isLatest(token)) planning = false;
		}
	}

	async function applyBundle(): Promise<void> {
		if (loading || formatting || planning || saving) return;
		if (yaml.trim() === '') {
			localError = 'Paste a YAML document first.';
			formatNotice = null;
			return;
		}
		if (!confirmationReady) return;
		const submitted = yaml;
		const planned = await planBundle();
		if (!planned || !open || yaml !== submitted) return;
		const required = requiredRepoNamesFromPlan(planned, warning?.repoNames ?? []);
		const requiredNames = required.length > 0 ? required : (warning?.repoNames ?? []);
		if (planRequiresConfirmation(planned) && !confirmationsSatisfied(requiredNames, confirmations)) {
			return;
		}
		const confirmNames = requiredNames.filter(
			(name) => (confirmations[name] ?? '').trim() === name
		);
		saving = true;
		localError = null;
		formatNotice = null;
		successNotice = null;
		const { token } = saveGuard.next();
		try {
			const result = await applyDeclarativeYaml(yamlApi, submitted, confirmNames);
			if (!result.ok) {
				if (!saveGuard.isLatest(token) || !open || yaml !== submitted) return;
				if (result.warning) {
					applyWarning(result.warning);
					localError = null;
				} else {
					localError = result.error;
				}
				return;
			}
			// The server mutation already succeeded: always refresh the page even
			// if the dialog was closed while apply was in flight.
			await onSaved?.();
			if (!saveGuard.isLatest(token) || !open || yaml !== submitted) return;
			plan = null;
			successNotice = describeApply(result.result);
			open = false;
		} finally {
			if (saveGuard.isLatest(token)) saving = false;
		}
	}

	async function saveEntity(): Promise<void> {
		if (loading || formatting || planning || saving) return;
		if (yaml.trim() === '') {
			localError = 'Paste a YAML document first.';
			formatNotice = null;
			return;
		}
		if (!confirmationReady) return;
		const submitted = yaml;
		const required = warning?.repoNames ?? [];
		const confirmName =
			required.length > 0 && confirmationsSatisfied(required, confirmations)
				? required[0]
				: '';
		saving = true;
		localError = null;
		formatNotice = null;
		successNotice = null;
		const { token } = saveGuard.next();
		try {
			const result =
				activeMode === 'edit' && entityId
					? await updateHookYamlDocument(yamlApi, entityId, submitted, confirmName)
					: activeMode === 'import'
						? await importHookYamlDocument(yamlApi, submitted, confirmName)
						: ({ ok: true } as const);
			if (!result.ok) {
				if (!saveGuard.isLatest(token) || !open) return;
				if (result.warning) {
					applyWarning(result.warning);
					localError = null;
				} else {
					localError = result.error;
				}
				return;
			}
			// The server mutation already succeeded: always refresh the page even
			// if the dialog was closed while saving was in flight.
			await onSaved?.();
			if (!saveGuard.isLatest(token) || !open || yaml !== submitted) return;
			open = false;
		} finally {
			if (saveGuard.isLatest(token)) saving = false;
		}
	}

	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		if (activeMode === 'view') return;
		if (activeMode === 'import' && importScope === 'bundle') {
			await applyBundle();
			return;
		}
		await saveEntity();
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content class="max-h-[90vh] overflow-y-auto sm:max-w-3xl">
		<Dialog.Header>
			<Dialog.Title class="text-lg font-semibold">{dialogTitle}</Dialog.Title>
			<Dialog.Description>{dialogDescription}</Dialog.Description>
		</Dialog.Header>
		<div class="text-sm text-muted-foreground">
			{#if activeMode === 'view'}
				<div class="space-y-4">
					{#if loading}
						<p class="text-xs text-slate-500 dark:text-slate-400">Loading canonical YAML…</p>
					{:else if localError}
						<Alert.Root variant="destructive">
							<Alert.Title>Could not load YAML</Alert.Title>
							<Alert.Description>{localError}</Alert.Description>
						</Alert.Root>
					{:else}
						<CodeBlock
							code={yaml}
							language="yaml"
							title={`${entityName ?? entityId ?? meta.label}.yaml`}
						/>
					{/if}
					<div class="flex flex-wrap justify-end gap-2">
						<Button variant="outline" disabled={busy} onclick={() => (open = false)}>Close</Button>
						<Button disabled={busy || !entityId} onclick={switchToEdit}>Edit YAML</Button>
					</div>
				</div>
			{:else}
				<form class="space-y-4" onsubmit={submit}>
					{#if activeMode === 'import'}
						<div class="space-y-1">
							<Label for="yaml-import-scope">Document type</Label>
							<select
								id="yaml-import-scope"
								class="h-10 w-full rounded-lg border border-slate-300 bg-white px-3 text-sm text-slate-900 shadow-sm outline-none focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/20 disabled:cursor-not-allowed disabled:opacity-50 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
								bind:value={importScope}
								onchange={handleScopeChange}
								disabled={busy}
							>
								<option value="entity">{meta.title} YAML</option>
								<option value="bundle">Bundle YAML (plan &amp; apply)</option>
							</select>
						</div>
					{/if}

					{#if activeMode === 'edit' && secretNotice}
						<Alert.Root class={semanticAlertClass.info}>
							<Alert.Title>Secrets are write-only</Alert.Title>
							<Alert.Description>{secretNotice}</Alert.Description>
						</Alert.Root>
					{/if}

					<div class="space-y-2">
						<div class="flex flex-wrap items-center justify-between gap-2">
							<Label for="entity-yaml-editor">{meta.title} YAML</Label>
							<div class="flex items-center gap-3">
								{#if activeMode === 'import'}
									<button
										type="button"
										class="text-xs font-medium text-indigo-600 hover:underline disabled:pointer-events-none disabled:opacity-50 dark:text-indigo-300"
										disabled={busy}
										onclick={useTemplate}
									>
										Use template
									</button>
								{/if}
								<label
									class="cursor-pointer text-xs font-medium text-indigo-600 hover:underline dark:text-indigo-300"
									class:pointer-events-none={busy}
									class:opacity-50={busy}
								>
									Load from file
									<input
										class="sr-only"
										type="file"
										accept=".yaml,.yml,text/yaml"
										disabled={busy}
										onchange={loadFile}
									/>
								</label>
							</div>
						</div>
						<Textarea
							id="entity-yaml-editor"
							class="min-h-[20rem] font-mono text-xs leading-relaxed"
							placeholder={activeMode === 'import' && importScope === 'bundle'
								? bundleYamlTemplate()
								: hookYamlTemplate()}
							bind:value={yaml}
							oninput={handleYamlInput}
							spellcheck={false}
							disabled={busy}
							required
						/>
						{#if loading}
							<p class="text-xs text-slate-500 dark:text-slate-400">Loading canonical YAML…</p>
						{:else if activeMode === 'edit'}
							<p class="text-xs text-slate-500 dark:text-slate-400">
								{secretNotice ??
									'Saving replaces the stored definition; omitted optional fields are cleared.'}
							</p>
						{:else}
							<p class="text-xs text-slate-500 dark:text-slate-400">
								{importScope === 'bundle'
									? 'Bundle YAML can declare repositories, sources, backups, hooks and jobs. Plan before apply to preview changes.'
									: `Author a version 1 ${meta.title} YAML document, then format or import it.`}
							</p>
						{/if}
					</div>

					{#if formatNotice}
						<Alert.Root class={semanticAlertClass.success}>
							<Alert.Title>Valid YAML</Alert.Title>
							<Alert.Description>{formatNotice}</Alert.Description>
						</Alert.Root>
					{/if}
					{#if successNotice}
						<Alert.Root class={semanticAlertClass.success}>
							<Alert.Title>YAML ready</Alert.Title>
							<Alert.Description>{successNotice}</Alert.Description>
						</Alert.Root>
					{/if}
					{#if localError}
						<Alert.Root variant="destructive">
							<Alert.Title>YAML operation failed</Alert.Title>
							<Alert.Description>{localError}</Alert.Description>
						</Alert.Root>
					{/if}

					{#if plan && activeMode === 'import' && importScope === 'bundle'}
						<div class="rounded-xl border border-slate-200 p-4 text-xs dark:border-slate-800">
							<p class="font-semibold">Bundle plan</p>
							<p class="mt-1">
								Creates:
								<span class="font-mono">
									{(plan.creates ?? []).map((item) => `${item.kind}/${item.name}`).join(', ') ||
										'none'}
								</span>
							</p>
							<p class="mt-1">
								Updates:
								<span class="font-mono">
									{(plan.updates ?? []).map((item) => `${item.kind}/${item.name}`).join(', ') ||
										'none'}
								</span>
							</p>
						</div>
					{/if}

					{#if nonBlockingWarningMessages.length > 0}
						<Alert.Root
							class={semanticAlertClass.warning}
							data-testid="yaml-non-blocking-warnings"
						>
							<Alert.Title>Plan warnings</Alert.Title>
							<Alert.Description>
								<ul class="list-disc space-y-1 pl-4">
									{#each nonBlockingWarningMessages as message (message)}
										<li>{message}</li>
									{/each}
								</ul>
								<p class="mt-2 text-xs">
									These warnings are informational and do not block apply.
								</p>
							</Alert.Description>
						</Alert.Root>
					{/if}

					{#if warning && warningRequiresConfirmation}
						<Alert.Root class={semanticAlertClass.warning}>
							<Alert.Title>Non-empty directory confirmation required</Alert.Title>
							<Alert.Description>
								{#if blockingWarningMessages.length > 1}
									<ul class="list-disc space-y-1 pl-4">
										{#each blockingWarningMessages as message (message)}
											<li>{message}</li>
										{/each}
									</ul>
								{:else}
									<p>{blockingWarningMessages[0] ?? BLOCKING_CONFIRMATION_FALLBACK}</p>
								{/if}
								<p class="mt-2 text-xs">
									Server <span class="font-mono">allow_init_nonempty_dir</span> is
									<span class="font-semibold"
										>{allowInitNonemptyDir === null
											? 'unknown'
											: allowInitNonemptyDir
												? 'enabled'
												: 'disabled'}</span
									>.
									{#if allowInitNonemptyDir === false}
										Initialization is blocked until the server runs with
										<span class="font-mono">DREY_ALLOW_INIT_NONEMPTY_DIR=true</span>.
									{/if}
								</p>
							</Alert.Description>
							<div class="mt-3 space-y-3">
								{#each warning.repoNames as repoName, index (repoName)}
									<div class="mt-3 space-y-1">
										<Label for={`confirm-repo-name-${index}`}>Confirm repository name</Label>
										<Input
											id={`confirm-repo-name-${index}`}
											type="text"
											value={confirmations[repoName] ?? ''}
											placeholder={repoName}
											autocomplete="off"
											spellcheck={false}
											disabled={busy}
											oninput={(event) => handleConfirmInput(repoName, event)}
										/>
										<p class="text-xs">
											Type <span class="font-mono font-semibold">{repoName}</span> exactly to unlock
											{activeMode === 'import' && importScope === 'bundle'
												? 'Apply bundle'
												: activeMode === 'edit'
													? 'Save changes'
													: `Import ${meta.label}`}.
										</p>
									</div>
								{/each}
							</div>
						</Alert.Root>
					{/if}

					<Dialog.Footer>
						<Button variant="outline" disabled={saving || formatting || planning} onclick={() => (open = false)}>
							Cancel
						</Button>
						{#if activeMode === 'import' && importScope === 'bundle'}
							<Button variant="outline" disabled={busy} onclick={planBundle}>
								{planning ? 'Planning…' : 'Plan bundle'}
							</Button>
						{/if}
						<Button variant="outline" disabled={busy} onclick={formatYaml}>
							{formatting ? 'Validating…' : 'Format / Validate'}
						</Button>
						<Button type="submit" disabled={busy || !confirmationReady}>
							{activeMode === 'edit'
								? saving
									? 'Saving…'
									: 'Save changes'
								: activeMode === 'import' && importScope === 'bundle'
									? saving
										? 'Applying…'
										: 'Apply bundle'
									: saving
										? 'Importing…'
										: `Import ${meta.label}`}
						</Button>
					</Dialog.Footer>
				</form>
			{/if}
		</div>
	</Dialog.Content>
</Dialog.Root>
