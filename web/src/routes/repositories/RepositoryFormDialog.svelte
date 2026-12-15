<script lang="ts">
	// svelte-guard-ignore: $effect blocks only reset/derive local form state from dialog props and never re-read the state they write.
	import { onDestroy } from 'svelte';
	import Alert from '$lib/components/Alert.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Dialog from '$lib/components/Dialog.svelte';
	import Input from '$lib/components/Input.svelte';
	import {
		defaultInitLocation,
		generateStrongPassword,
		type Repository,
		type RepositoryFormValues,
		type RepositoryOrigin,
		type RepositoryType,
		type ValidateRepositoryPathResponse
	} from '$lib/repositories/flow';

	interface Props {
		open?: boolean;
		mode: 'create' | 'edit';
		repository?: Repository | null;
		defaultRepoDir?: string;
		saving?: boolean;
		error?: string | null;
		onSubmit: (values: RepositoryFormValues) => Promise<boolean>;
		onValidatePath: (location: string, origin: RepositoryOrigin) => Promise<ValidateRepositoryPathResponse>;
	}

	let {
		open = $bindable(false),
		mode,
		repository = null,
		defaultRepoDir = '',
		saving = false,
		error = null,
		onSubmit,
		onValidatePath
	}: Props = $props();

	const VALIDATION_DEBOUNCE_MS = 400;

	let name = $state('');
	let type = $state<RepositoryType>('local');
	let location = $state('');
	let origin = $state<RepositoryOrigin>('init');
	let password = $state('');
	let managedBy = $state('');
	let customPath = $state(false);
	let showPassword = $state(false);
	let validation = $state<ValidateRepositoryPathResponse | null>(null);
	let validating = $state(false);
	let validationError = $state<string | null>(null);
	let validationTimer: ReturnType<typeof setTimeout> | null = null;
	let validationRequestSeq = 0;

	const lockedInitPath = $derived(
		mode === 'create' && type === 'local' && origin === 'init' && !customPath
	);

	$effect(() => {
		if (!open) {
			clearValidationTimer();
			validationRequestSeq += 1;
			return;
		}
		const current = repository;
		validationRequestSeq += 1;
		clearValidationTimer();
		name = current?.name ?? '';
		type = (current?.type as RepositoryType | undefined) ?? 'local';
		location = current?.location ?? '';
		origin = (current?.origin as RepositoryOrigin | undefined) ?? 'init';
		managedBy = current?.managed_by ?? '';
		password = '';
		customPath = mode === 'edit';
		showPassword = false;
		validation = null;
		validating = false;
		validationError = null;
	});

	$effect(() => {
		if (!open || mode !== 'create' || type !== 'local' || origin !== 'init' || customPath) return;
		location = defaultInitLocation(defaultRepoDir, name);
	});

	onDestroy(() => {
		clearValidationTimer();
		validationRequestSeq += 1;
	});

	const validationVariant = $derived(
		validation && validation.warning
			? 'warning'
			: validation && (origin === 'init' ? validation.valid_for_init : validation.valid_for_attach)
				? 'success'
				: 'info'
	);

	function clearValidationTimer(): void {
		if (validationTimer !== null) {
			clearTimeout(validationTimer);
			validationTimer = null;
		}
	}

	function invalidatePendingValidation(): void {
		validationRequestSeq += 1;
		validation = null;
		validationError = null;
		validating = false;
	}

	function resetPathValidation(): void {
		clearValidationTimer();
		invalidatePendingValidation();
	}

	function handleTypeChange(): void {
		resetPathValidation();
	}

	function handleOriginChange(): void {
		resetPathValidation();
	}

	function scheduleAttachValidation(): void {
		if (!open || type !== 'local' || origin !== 'attach') return;
		clearValidationTimer();
		invalidatePendingValidation();
		validationTimer = setTimeout(() => {
			validationTimer = null;
			if (open && type === 'local' && origin === 'attach') void validatePath();
		}, VALIDATION_DEBOUNCE_MS);
	}

	function handleLocationInput(): void {
		if (type === 'local' && origin === 'attach') {
			scheduleAttachValidation();
		} else {
			clearValidationTimer();
			invalidatePendingValidation();
		}
	}

	function handleLocationBlur(): void {
		clearValidationTimer();
		if (type === 'local') void validatePath();
	}

	function toggleCustomPath(checked: boolean): void {
		customPath = checked;
		if (!checked) location = defaultInitLocation(defaultRepoDir, name);
		clearValidationTimer();
		invalidatePendingValidation();
	}

	function useGeneratedPassword(): void {
		password = generateStrongPassword();
		showPassword = true;
	}

	async function validatePath(): Promise<void> {
		if (type !== 'local') return;
		const trimmed = location.trim();
		if (!trimmed) {
			clearValidationTimer();
			validationRequestSeq += 1;
			validation = null;
			validationError = null;
			validating = false;
			return;
		}
		const requestSeq = ++validationRequestSeq;
		validating = true;
		validationError = null;
		try {
			const result = await onValidatePath(trimmed, origin);
			if (requestSeq !== validationRequestSeq) return;
			validation = result;
			if (origin === 'attach' && !name.trim() && result.suggested_name) {
				name = result.suggested_name;
			}
		} catch (error) {
			if (requestSeq !== validationRequestSeq) return;
			validation = null;
			validationError = error instanceof Error ? error.message : 'Path validation failed.';
		} finally {
			if (requestSeq === validationRequestSeq) validating = false;
		}
	}

	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		const saved = await onSubmit({ name, type, location, origin, password, managedBy });
		if (saved) {
			password = '';
			clearValidationTimer();
			validationRequestSeq += 1;
			open = false;
		}
	}
</script>

<Dialog
	bind:open
	maxWidth="max-w-2xl"
	title={mode === 'create' ? 'Add repository' : 'Edit repository'}
	description={mode === 'create'
		? 'Initialize a new local restic repository or attach an existing one.'
		: 'Update the repository metadata. Leave the password blank to keep it unchanged.'}
>
	<form class="space-y-4" onsubmit={submit}>
		<div class="space-y-2">
			<label class="text-sm font-medium" for="repository-name">
				Name<span class="ml-0.5 text-rose-500" aria-hidden="true">*</span>
			</label>
			<Input
				id="repository-name"
				name="repository-name"
				bind:value={name}
				placeholder="e.g. prod-backups"
				autocomplete="off"
				required
			/>
		</div>

		{#if mode === 'create'}
			<div class="grid gap-4 sm:grid-cols-2">
				<div class="space-y-2">
					<label class="text-sm font-medium" for="repository-type">
						Type<span class="ml-0.5 text-rose-500" aria-hidden="true">*</span>
					</label>
					<select
						id="repository-type"
						name="repository-type"
						bind:value={type}
						onchange={handleTypeChange}
						required
						class="h-10 w-full rounded-lg border border-slate-300 bg-white px-3 text-sm text-slate-900 shadow-sm outline-none transition focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/20 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
					>
						<option value="local">local (filesystem path)</option>
						<option value="rest">rest (REST server)</option>
					</select>
				</div>
				<div class="space-y-2">
					<label class="text-sm font-medium" for="repository-origin">
						Origin<span class="ml-0.5 text-rose-500" aria-hidden="true">*</span>
					</label>
					<select
						id="repository-origin"
						name="repository-origin"
						bind:value={origin}
						onchange={handleOriginChange}
						required
						class="h-10 w-full rounded-lg border border-slate-300 bg-white px-3 text-sm text-slate-900 shadow-sm outline-none transition focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/20 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
					>
						<option value="init">init — create a new repository</option>
						<option value="attach">attach — adopt an existing repository</option>
					</select>
				</div>
			</div>
		{:else}
			<div class="flex flex-wrap items-center gap-2">
				<Badge variant="muted">{repository?.type ?? type}</Badge>
				<Badge variant={repository?.origin === 'attach' ? 'warning' : 'success'}>
					{repository?.origin ?? origin}
				</Badge>
				<span class="text-xs text-slate-500 dark:text-slate-400">
					Type and origin cannot be changed after creation.
				</span>
			</div>
		{/if}

		<div class="space-y-2">
			<label class="text-sm font-medium" for="repository-location">
				{type === 'rest' ? 'REST URL' : 'Filesystem path'}<span
					class="ml-0.5 text-rose-500"
					aria-hidden="true">*</span
				>
			</label>
			<Input
				id="repository-location"
				name="repository-location"
				bind:value={location}
				placeholder={type === 'rest' ? 'rest:https://backup.example.com/prod' : '/srv/restic/prod'}
				autocomplete="off"
				spellcheck={false}
				class={lockedInitPath
					? 'bg-slate-100 dark:bg-slate-800/60 text-slate-500 cursor-not-allowed select-none'
					: ''}
				disabled={lockedInitPath}
				oninput={handleLocationInput}
				onblur={handleLocationBlur}
				required
			/>
			{#if mode === 'create' && type === 'local' && origin === 'init'}
				<label class="flex items-center gap-2 text-xs text-slate-600 dark:text-slate-300">
					<input
						type="checkbox"
						checked={customPath}
						onchange={(event) => toggleCustomPath(event.currentTarget.checked)}
						class="h-4 w-4 rounded border-slate-300 text-indigo-600 focus:ring-indigo-500"
					/>
					Custom path (unlocks the default &lt;default_repo_dir&gt;/&lt;name&gt; location)
				</label>
				<p class="text-xs text-slate-500 dark:text-slate-400">
					Default repository directory: <code>{defaultRepoDir || 'not reported by the server'}</code>
				</p>
			{/if}
			{#if type === 'local'}
				<div class="flex flex-wrap items-center gap-2 text-xs text-slate-500 dark:text-slate-400">
					<span>
						{origin === 'init'
							? 'init requires a missing or empty directory.'
							: 'attach requires an existing restic repository. Validation runs automatically.'}
					</span>
					{#if validating}<span class="font-medium text-indigo-600 dark:text-indigo-300">Validating path…</span>{/if}
				</div>
			{/if}
			{#if validationError}
				<Alert variant="error" title="Path validation failed">{validationError}</Alert>
			{:else if validation}
				<Alert variant={validationVariant} title={`Path is ${validation.state.replaceAll('_', ' ')}`}>
					{validation.message}
					{#if validation.warning}<p class="mt-1 font-medium">{validation.warning}</p>{/if}
					{#if validation.suggested_name}
						<p class="mt-1 text-xs">Suggested name: <code>{validation.suggested_name}</code></p>
					{/if}
				</Alert>
			{/if}
		</div>

		<div class="space-y-2">
			<label class="text-sm font-medium" for="repository-password">
				Repository password{#if mode === 'create'}<span class="ml-0.5 text-rose-500" aria-hidden="true"
						>*</span
					>{/if}
			</label>
			<div class="flex flex-wrap items-center gap-2">
				<Input
					id="repository-password"
					name="repository-password"
					type={showPassword ? 'text' : 'password'}
					bind:value={password}
					placeholder={mode === 'create' ? 'Choose a strong password' : 'Leave blank to keep current password'}
					autocomplete="new-password"
					spellcheck={false}
					required={mode === 'create'}
					class="min-w-48 flex-1"
				/>
				<Button
					variant="outline"
					size="sm"
					onclick={() => (showPassword = !showPassword)}
					aria-label={showPassword ? 'Hide password' : 'Show password'}
				>
					{showPassword ? 'Hide' : 'Show'}
				</Button>
				<Button variant="secondary" size="sm" onclick={useGeneratedPassword}>
					Generate strong password
				</Button>
			</div>
			<p class="text-xs text-slate-500 dark:text-slate-400">
				The password is sent to the control plane and always displayed as *** afterwards.
			</p>
		</div>

		<div class="space-y-2">
			<label class="text-sm font-medium" for="repository-managed-by">Managed by</label>
			<Input
				id="repository-managed-by"
				name="repository-managed-by"
				bind:value={managedBy}
				placeholder="ui (default)"
				autocomplete="off"
			/>
		</div>

		{#if error}<Alert variant="error" title="Repository not saved">{error}</Alert>{/if}

		<div class="flex justify-end">
			<Button type="submit" disabled={saving}>
				{saving ? 'Saving…' : mode === 'create' ? 'Create repository' : 'Save changes'}
			</Button>
		</div>
	</form>
</Dialog>
