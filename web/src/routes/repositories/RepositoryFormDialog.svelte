<script lang="ts">
	import Alert from '$lib/components/Alert.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Dialog from '$lib/components/Dialog.svelte';
	import Input from '$lib/components/Input.svelte';
	import type {
		Repository,
		RepositoryFormValues,
		RepositoryOrigin,
		RepositoryType
	} from '$lib/repositories/flow';

	interface Props {
		open?: boolean;
		mode: 'create' | 'edit';
		repository?: Repository | null;
		saving?: boolean;
		error?: string | null;
		onSubmit: (values: RepositoryFormValues) => Promise<boolean>;
	}

	let {
		open = $bindable(false),
		mode,
		repository = null,
		saving = false,
		error = null,
		onSubmit
	}: Props = $props();

	let name = $state('');
	let type = $state<RepositoryType>('local');
	let location = $state('');
	let origin = $state<RepositoryOrigin>('init');
	let password = $state('');
	let managedBy = $state('');

	$effect(() => {
		if (!open) return;
		const current = repository;
		name = current?.name ?? '';
		type = (current?.type as RepositoryType | undefined) ?? 'local';
		location = current?.location ?? '';
		origin = (current?.origin as RepositoryOrigin | undefined) ?? 'init';
		managedBy = current?.managed_by ?? '';
		password = '';
	});

	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		const saved = await onSubmit({ name, type, location, origin, password, managedBy });
		if (saved) {
			password = '';
			open = false;
		}
	}
</script>

<Dialog
	bind:open
	title={mode === 'create' ? 'Add repository' : 'Edit repository'}
	description={mode === 'create'
		? 'Initialize a new local restic repository or attach an existing one.'
		: 'Update the repository metadata. Leave the password blank to keep it unchanged.'}
>
	<form class="space-y-4" onsubmit={submit}>
		<div class="space-y-2">
			<label class="text-sm font-medium" for="repository-name">Name</label>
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
					<label class="text-sm font-medium" for="repository-type">Type</label>
					<select
						id="repository-type"
						name="repository-type"
						bind:value={type}
						class="h-10 w-full rounded-lg border border-slate-300 bg-white px-3 text-sm text-slate-900 shadow-sm outline-none transition focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/20 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
					>
						<option value="local">local (filesystem path)</option>
						<option value="rest">rest (REST server)</option>
					</select>
				</div>
				<div class="space-y-2">
					<label class="text-sm font-medium" for="repository-origin">Origin</label>
					<select
						id="repository-origin"
						name="repository-origin"
						bind:value={origin}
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
				{type === 'rest' ? 'REST URL' : 'Filesystem path'}
			</label>
			<Input
				id="repository-location"
				name="repository-location"
				bind:value={location}
				placeholder={type === 'rest' ? 'rest:https://backup.example.com/prod' : '/srv/restic/prod'}
				autocomplete="off"
				spellcheck={false}
				required
			/>
		</div>

		<div class="space-y-2">
			<label class="text-sm font-medium" for="repository-password">Repository password</label>
			<Input
				id="repository-password"
				name="repository-password"
				type="password"
				bind:value={password}
				placeholder={mode === 'create' ? 'Choose a strong password' : 'Leave blank to keep current password'}
				autocomplete="new-password"
				spellcheck={false}
				required={mode === 'create'}
			/>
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
