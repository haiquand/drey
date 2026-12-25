<script lang="ts">
	import { onMount, tick } from 'svelte';
	import { beforeNavigate, goto } from '$app/navigation';
	import { toast } from 'svelte-sonner';
	import AlertCircleIcon from '@lucide/svelte/icons/alert-circle';
	import CheckCircle2Icon from '@lucide/svelte/icons/check-circle-2';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import CornerLeftUpIcon from '@lucide/svelte/icons/corner-left-up';
	import FolderRootIcon from '@lucide/svelte/icons/folder-root';
	import LockIcon from '@lucide/svelte/icons/lock';
	import RotateCwIcon from '@lucide/svelte/icons/rotate-cw';
	import ServerIcon from '@lucide/svelte/icons/server';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import XIcon from '@lucide/svelte/icons/x';
	import * as Alert from '$lib/components/ui/alert';
	import * as AlertDialog from '$lib/components/ui/alert-dialog';
	import * as Breadcrumb from '$lib/components/ui/breadcrumb';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import * as Card from '$lib/components/ui/card';
	import { Input } from '$lib/components/ui/input';
	import { Label } from '$lib/components/ui/label';
	import * as Select from '$lib/components/ui/select';
	import { Textarea } from '$lib/components/ui/textarea';
	import * as Tooltip from '$lib/components/ui/tooltip';
	import { createAgentsApi } from '$lib/agents/client';
	import { agentStatusKind, type Agent } from '$lib/agents/flow';
	import { createLatestRequestGuard } from '$lib/async/latest-request';
	import { i18n } from '$lib/i18n/index.svelte';
	import { runtimeState } from '$lib/runtime-state.svelte';
	import GitOpsOnlyBadge from '$lib/components/GitOpsOnlyBadge.svelte';
	import GitOpsOnlyBanner from '$lib/components/GitOpsOnlyBanner.svelte';
	import { copyTextToClipboard } from '$lib/components/clipboard';
	import { createSourcesApi } from '$lib/sources/client';
	import {
		LOCAL_HOST_VALUE,
		addPresetExclude,
		agentHostAvailability,
		agentIdToHostValue,
		canLocatePath,
		cloneSourceDraft,
		describeError,
		emptySourceDraft,
		excludesToText,
		hostValueToAgentId,
		isBrowseRootForbiddenError,
		isPathMissing,
		isSourceDraftDirty,
		loadTreeAncestorsWithinRoot,
		normalizeDefaultSourceDir,
		parseConflictBackupNames,
		parseExcludeLines,
		resolveAgentName,
		resolveConflictBackupRefs,
		resolveLocalInitialBrowseRequest,
		selectTreePath,
		selectableAgentsForSource,
		sourcePathErrorCode,
		sourceToCanonicalYaml,
		sourceToDraft,
		sourceTreeErrorKind,
		treeNavigationState,
		treeSelectionOptions,
		unselectTreePath,
		validateSourceDraft,
		yamlCopyBlockReason,
		type FsTreeEntry,
		type FsTreeResponse,
		type Source,
		type SourceBackupRef,
		type SourceDraft
	} from '$lib/sources/flow';
	import {
		canonicalTreePath,
		type FileTreeEntry
	} from '$lib/components/file-tree';
	import {
		gitManagedTitle,
		isGitManaged
	} from '$lib/syncs/flow';
	import { tokenizeYamlLine, yamlTokenClass } from '$lib/backups/v3/yaml';
	import DeleteSourceDialog from './DeleteSourceDialog.svelte';
	import SourceTree from './SourceTree.svelte';
	import { cn } from '$lib/utils';

	interface Props {
		mode: 'new' | 'config';
		sourceId?: string;
	}

	let { mode, sourceId = '' }: Props = $props();

	const api = createSourcesApi();
	const agentsApi = createAgentsApi();
	const EXCLUDE_PRESETS = ['.DS_Store', 'node_modules/', '.git/', '*.tmp', '__pycache__/'];
	const loadGuard = createLatestRequestGuard();
	const treeGuard = createLatestRequestGuard();

	let loading = $state(true);
	let loadError = $state<string | null>(null);
	let notFound = $state(false);
	let saving = $state(false);
	let deleting = $state(false);
	let deleteOpen = $state(false);
	let deleteError = $state<string | null>(null);

	let sources = $state<Source[]>([]);
	let agents = $state<Agent[]>([]);
	let agentsLoadError = $state(false);
	let agentsRetrying = $state(false);
	let defaultSourceDir = $state('/');
	let source = $state<Source | null>(null);
	let usedBy = $state<SourceBackupRef[]>([]);
	let missingPaths = $state<string[]>([]);
	let draft = $state<SourceDraft>(emptySourceDraft());
	let initial = $state<SourceDraft>(emptySourceDraft());
	let excludesText = $state('');

	interface TreeRetryTarget {
		kind: 'root' | 'nav' | 'expand';
		path?: string;
		origin?: 'parent' | 'root';
	}

	let rootEntries = $state<FileTreeEntry[]>([]);
	let childrenByPath = $state<Record<string, FileTreeEntry[]>>({});
	let expandedPaths = $state<Set<string>>(new Set());
	let truncatedPaths = $state<Set<string>>(new Set());
	let rootPath = $state('/');
	let treeLoading = $state(false);
	let treeLoadingPath = $state<string | null>(null);
	let treeError = $state<string | null>(null);
	let treeErrorRetryable = $state(false);
	let treeRetryTarget = $state<TreeRetryTarget | null>(null);
	let navNotice = $state<string | null>(null);
	let parentForbiddenPaths = $state<Set<string>>(new Set());
	let rootForbidden = $state(false);
	let hostSwitchNotice = $state<string | null>(null);
	let highlightedPath = $state<string | null>(null);
	let manualPath = $state('');
	let manualPathError = $state<string | null>(null);
	let localError = $state<string | null>(null);
	let pathsTouched = $state(false);
	let saveAttempted = $state(false);

	let allowLeave = false;
	let leaveDialogOpen = $state(false);
	let pendingUrl = $state<string | null>(null);

	const gitopsOnly = $derived(runtimeState.gitopsOnly);
	const gitops = $derived(mode === 'config' && source ? isGitManaged(source.managed_by) : false);
	const editable = $derived(!gitops && !gitopsOnly);
	const controlsDisabled = $derived(!editable || saving);
	const dirty = $derived(!gitopsOnly && isSourceDraftDirty(draft, initial));
	const selectedAgentId = $derived((draft.agent_id ?? '').trim());
	const selectedHostValue = $derived(agentIdToHostValue(selectedAgentId));
	const hostOptions = $derived(selectableAgentsForSource(agents));
	const selectedAgent = $derived(
		selectedAgentId ? (agents.find((agent) => agent.id === selectedAgentId) ?? null) : null
	);
	const selectedAgentName = $derived(resolveAgentName(selectedAgentId, agents));
	const hostAvailability = $derived(agentHostAvailability(selectedAgentId, agents));
	const canBrowseHost = $derived(hostAvailability === 'local' || hostAvailability === 'online');
	const yamlBlockReason = $derived(
		yamlCopyBlockReason({
			agentId: selectedAgentId,
			agentName: selectedAgentName,
			agentsLoadError
		})
	);
	const navState = $derived(
		treeNavigationState(rootPath, {
			loading: treeLoading || saving,
			parentForbidden: parentForbiddenPaths.has(canonicalTreePath(rootPath || '/') || '/'),
			rootForbidden
		})
	);
	const validation = $derived(
		validateSourceDraft(draft, sources, mode === 'config' ? sourceId : null)
	);
	const canSave = $derived(validation.valid && !saving && editable);
	const yamlText = $derived(sourceToCanonicalYaml(draft, selectedAgentName || undefined));
	const yamlLines = $derived(yamlText.replace(/\n$/, '').split('\n'));
	const title = $derived(
		mode === 'new'
			? i18n.t('sources.new.title')
			: i18n.t('sources.config.title', { name: source?.name ?? '' })
	);
	const hintText = $derived(
		mode === 'new'
			? validation.hint === 'nameRequired'
				? i18n.t('sources.config.action.nameRequired')
				: validation.hint === 'nameDuplicate'
					? i18n.t('sources.config.action.nameDuplicate')
					: validation.hint === 'needPath'
						? i18n.t('sources.config.action.needPath')
						: validation.hint === 'invalidPaths'
							? i18n.t('sources.config.action.invalidPaths')
							: validation.hint === 'invalidExcludes'
								? i18n.t('sources.config.action.invalidExcludes')
								: i18n.t('sources.config.action.ready')
			: i18n.t('sources.config.action.unsaved')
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

	async function load(): Promise<void> {
		loading = true;
		loadError = null;
		notFound = false;
		const { token } = loadGuard.next();
		try {
			await runtimeState.ensureLoaded();
			if (!loadGuard.isLatest(token)) return;
			if (runtimeState.gitopsOnly) return;
			let agentsFailed = false;
			const [allSources, backups, agentList, stateDefaultDir] = await Promise.all([
				api.listSources(),
				api.listBackups(),
				agentsApi.listAgents().catch(() => {
					agentsFailed = true;
					return [] as Agent[];
				}),
				api.getDefaultSourceDir().catch(() => '/')
			]);
			if (!loadGuard.isLatest(token)) return;
			sources = allSources;
			agents = agentList;
			agentsLoadError = agentsFailed;
			defaultSourceDir = normalizeDefaultSourceDir(stateDefaultDir);
			hostSwitchNotice = null;
			navNotice = null;
			parentForbiddenPaths = new Set();
			rootForbidden = false;
			treeRetryTarget = null;
			if (mode === 'config') {
				let loaded: Source;
				try {
					loaded = await api.getSource(sourceId);
				} catch {
					if (loadGuard.isLatest(token)) notFound = true;
					return;
				}
				if (!loadGuard.isLatest(token)) return;
				source = loaded;
				draft = sourceToDraft(loaded);
				initial = cloneSourceDraft(draft);
				pathsTouched = false;
				saveAttempted = false;
				excludesText = excludesToText(draft.excludes);
				missingPaths = loaded.agent_id ? [] : [...(loaded.missing_paths ?? [])];
				usedBy = backups.filter((backup) => backup.source_id === loaded.id);
				rootPath = loaded.agent_id ? '/' : defaultSourceDir;
			} else {
				source = null;
				draft = emptySourceDraft();
				initial = cloneSourceDraft(draft);
				pathsTouched = false;
				saveAttempted = false;
				excludesText = '';
				missingPaths = [];
				usedBy = [];
				rootPath = defaultSourceDir;
			}
			await loadRootTree();
		} catch (caught) {
			if (loadGuard.isLatest(token)) loadError = describeError(caught);
		} finally {
			if (loadGuard.isLatest(token)) loading = false;
		}
	}

	async function retryLoadAgents(): Promise<void> {
		if (agentsRetrying) return;
		agentsRetrying = true;
		try {
			const agentList = await agentsApi.listAgents();
			agents = agentList;
			agentsLoadError = false;
			if (selectedAgentId && canBrowseHost) {
				await loadRootTree();
			}
		} catch {
			agentsLoadError = true;
		} finally {
			agentsRetrying = false;
		}
	}

	function mapEntry(entry: FsTreeEntry): FileTreeEntry {
		return {
			name: entry.name,
			path: entry.path,
			isDir: entry.is_dir,
			hasChildren: entry.has_children,
			...(typeof entry.size === 'number' ? { size: entry.size } : {})
		};
	}

	function hostStatusLabel(agent: Agent): string {
		const kind = agentStatusKind(agent);
		if (kind === 'online') return i18n.t('sources.config.host.statusOnline');
		if (kind === 'waiting') return i18n.t('sources.config.host.statusWaiting');
		return i18n.t('sources.config.host.statusOffline');
	}

	function formatTreeError(
		caught: unknown,
		isRemote = Boolean(selectedAgentId)
	): { message: string; retryable: boolean } {
		const kind = sourceTreeErrorKind(caught, { isRemote });
		if (kind === 'agent_offline') {
			return { message: i18n.t('sources.config.tree.errorAgentOffline'), retryable: true };
		}
		if (kind === 'agent_revoked') {
			return { message: i18n.t('sources.config.tree.errorAgentRevoked'), retryable: false };
		}
		if (kind === 'agent_timeout') {
			return { message: i18n.t('sources.config.tree.errorAgentTimeout'), retryable: true };
		}
		if (kind === 'agent_error') {
			return { message: i18n.t('sources.config.tree.errorAgentGeneric'), retryable: true };
		}
		if (kind === 'permission_denied') {
			return { message: i18n.t('sources.config.tree.errorPermissionDenied'), retryable: false };
		}
		if (kind === 'forbidden') {
			return { message: i18n.t('sources.config.tree.browseRootBoundary'), retryable: false };
		}
		if (kind === 'not_found') {
			return { message: i18n.t('sources.config.tree.errorNotFound'), retryable: false };
		}
		return { message: describeError(caught), retryable: true };
	}

	async function browseHostTree(agentId: string, path?: string): Promise<FsTreeResponse> {
		if (agentId) {
			return api.browseAgentTree(agentId, path || '/', true);
		}
		return api.browseTree(path, true);
	}

	function handleHostChange(value: string): void {
		if (!editable || saving) return;
		const nextAgentId = hostValueToAgentId(value);
		const prevAgentId = selectedAgentId;
		if (nextAgentId === prevAgentId) return;

		if (nextAgentId) {
			draft.agent_id = nextAgentId;
			missingPaths = [];
		} else {
			delete draft.agent_id;
			missingPaths = source && !source.agent_id ? [...(source.missing_paths ?? [])] : [];
		}

		// Keep existing paths and exclude rules; warn gently when paths are already selected.
		hostSwitchNotice =
			draft.paths.length > 0
				? i18n.t('sources.config.host.switchedKeepPaths', { n: draft.paths.length })
				: null;

		treeGuard.next();
		rootEntries = [];
		childrenByPath = {};
		expandedPaths = new Set();
		truncatedPaths = new Set();
		rootPath = nextAgentId ? '/' : defaultSourceDir;
		highlightedPath = null;
		treeError = null;
		treeErrorRetryable = false;
		treeRetryTarget = null;
		navNotice = null;
		parentForbiddenPaths = new Set();
		rootForbidden = false;
		treeLoadingPath = null;
		localError = null;
		void loadRootTree();
	}

	async function loadRootTree(targetPath?: string): Promise<void> {
		const agentId = selectedAgentId;
		const isRemote = Boolean(agentId);
		if (!canBrowseHost) {
			treeGuard.next();
			treeLoading = false;
			treeLoadingPath = null;
			treeError = null;
			treeErrorRetryable = false;
			treeRetryTarget = null;
			rootEntries = [];
			childrenByPath = {};
			expandedPaths = new Set();
			truncatedPaths = new Set();
			rootPath = isRemote ? '/' : defaultSourceDir;
			return;
		}
		const { token } = treeGuard.next();
		treeLoading = true;
		treeLoadingPath = null;
		treeError = null;
		treeErrorRetryable = false;
		treeRetryTarget = null;
		navNotice = null;
		const localReq = isRemote
			? null
			: resolveLocalInitialBrowseRequest(defaultSourceDir, targetPath);
		const requested = isRemote ? (targetPath ?? '/') : localReq!.requested;
		const retryPath = isRemote ? (targetPath ?? '/') : targetPath !== undefined ? localReq!.retryPath : undefined;
		try {
			let tree: FsTreeResponse;
			try {
				tree = await browseHostTree(agentId, requested);
			} catch (initialError) {
				const kind = sourceTreeErrorKind(initialError, { isRemote: false });
				if (
					!isRemote &&
					localReq?.allowFallback &&
					(kind === 'forbidden' || kind === 'not_found')
				) {
					tree = await browseHostTree('', undefined);
				} else {
					throw initialError;
				}
			}
			if (!treeGuard.isLatest(token) || agentId !== selectedAgentId) return;
			const root = canonicalTreePath(tree.path || requested || (isRemote ? '/' : defaultSourceDir));
			const mapped = (tree.entries ?? []).map(mapEntry);
			rootEntries = mapped;
			rootPath = root;
			childrenByPath = { [root]: mapped };
			expandedPaths = new Set();
			truncatedPaths = new Set(tree.truncated ? [root] : []);
		} catch (caught) {
			if (!treeGuard.isLatest(token) || agentId !== selectedAgentId) return;
			const formatted = formatTreeError(caught, isRemote);
			treeError = formatted.message;
			treeErrorRetryable = formatted.retryable;
			treeRetryTarget = formatted.retryable ? { kind: 'root', path: retryPath } : null;
			rootEntries = [];
		} finally {
			if (treeGuard.isLatest(token)) treeLoading = false;
		}
	}

	async function navigateToDirectory(targetPath: string, origin: 'parent' | 'root'): Promise<void> {
		if (!canBrowseHost || treeLoading || saving) return;
		const agentId = selectedAgentId;
		const isRemote = Boolean(agentId);
		const canonicalTarget = canonicalTreePath(targetPath || '/') || '/';
		const currentRoot = canonicalTreePath(rootPath || '/') || '/';
		const { token } = treeGuard.next();
		treeLoading = true;
		treeLoadingPath = null;
		treeError = null;
		treeErrorRetryable = false;
		treeRetryTarget = null;
		navNotice = null;
		try {
			const tree = await browseHostTree(agentId, canonicalTarget);
			if (!treeGuard.isLatest(token) || agentId !== selectedAgentId) return;
			const nextRoot = canonicalTreePath(tree.path || canonicalTarget) || '/';
			const mapped = (tree.entries ?? []).map(mapEntry);
			rootEntries = mapped;
			rootPath = nextRoot;
			childrenByPath = { ...childrenByPath, [nextRoot]: mapped };
			expandedPaths = new Set();
			truncatedPaths = new Set(tree.truncated ? [nextRoot] : []);
			highlightedPath = null;
		} catch (caught) {
			if (!treeGuard.isLatest(token) || agentId !== selectedAgentId) return;
			if (!isRemote && isBrowseRootForbiddenError(caught)) {
				if (origin === 'root' || canonicalTarget === '/') {
					rootForbidden = true;
				}
				if (origin === 'parent') {
					parentForbiddenPaths = new Set([...parentForbiddenPaths, currentRoot]);
				}
				navNotice = i18n.t('sources.config.tree.browseRootBoundary');
				return;
			}
			const formatted = formatTreeError(caught, isRemote);
			treeError = formatted.message;
			treeErrorRetryable = formatted.retryable;
			treeRetryTarget = formatted.retryable
				? { kind: 'nav', path: canonicalTarget, origin }
				: null;
		} finally {
			if (treeGuard.isLatest(token)) treeLoading = false;
		}
	}

	function goParentDir(): void {
		if (!navState.canGoUp || !navState.parentPath) return;
		void navigateToDirectory(navState.parentPath, 'parent');
	}

	function goRootDir(): void {
		if (!navState.canGoRoot) return;
		void navigateToDirectory('/', 'root');
	}

	async function loadDirectoryChildren(path: string): Promise<void> {
		if (treeLoading) return;
		const agentId = selectedAgentId;
		const isRemote = Boolean(agentId);
		const { token } = treeGuard.next();
		treeLoading = false;
		treeLoadingPath = path;
		treeError = null;
		treeErrorRetryable = false;
		treeRetryTarget = null;
		try {
			const tree = await browseHostTree(agentId, path);
			if (!treeGuard.isLatest(token) || agentId !== selectedAgentId) return;
			const mapped = (tree.entries ?? []).map(mapEntry);
			childrenByPath = { ...childrenByPath, [path]: mapped };
			const nextTruncated = new Set(truncatedPaths);
			if (tree.truncated) nextTruncated.add(path);
			else nextTruncated.delete(path);
			truncatedPaths = nextTruncated;
			expandedPaths = new Set([...expandedPaths, path]);
		} catch (caught) {
			if (!treeGuard.isLatest(token) || agentId !== selectedAgentId) return;
			if (!isRemote && isBrowseRootForbiddenError(caught)) {
				navNotice = i18n.t('sources.config.tree.browseRootBoundary');
			} else {
				const formatted = formatTreeError(caught, isRemote);
				treeError = formatted.message;
				treeErrorRetryable = formatted.retryable;
				treeRetryTarget = formatted.retryable ? { kind: 'expand', path } : null;
			}
		} finally {
			if (treeGuard.isLatest(token)) treeLoadingPath = null;
		}
	}

	async function toggleDirectory(entry: FileTreeEntry): Promise<void> {
		if (!canBrowseHost || saving) return;
		const path = canonicalTreePath(entry.path || entry.name);
		if (expandedPaths.has(path)) {
			const next = new Set(expandedPaths);
			next.delete(path);
			expandedPaths = next;
			return;
		}
		if (childrenByPath[path] !== undefined) {
			expandedPaths = new Set([...expandedPaths, path]);
			return;
		}
		await loadDirectoryChildren(path);
	}

	function retryTreeAction(): void {
		const target = treeRetryTarget;
		if (!target) {
			void loadRootTree();
			return;
		}
		if (target.kind === 'expand' && target.path) {
			void loadDirectoryChildren(target.path);
			return;
		}
		if (target.kind === 'nav' && target.path) {
			void navigateToDirectory(target.path, target.origin ?? 'parent');
			return;
		}
		void loadRootTree(target.path);
	}

	function handleSelect(entry: FileTreeEntry, path: string, checked: boolean): void {
		if (controlsDisabled) return;
		pathsTouched = true;
		const options = treeSelectionOptions(rootPath, truncatedPaths);
		draft.paths = checked
			? selectTreePath(draft.paths, path, childrenByPath, options)
			: unselectTreePath(draft.paths, path, childrenByPath, options);
		localError = null;
	}

	function removePath(path: string): void {
		if (controlsDisabled) return;
		pathsTouched = true;
		draft.paths = unselectTreePath(
			draft.paths,
			path,
			childrenByPath,
			treeSelectionOptions(rootPath, truncatedPaths)
		);
		localError = null;
	}

	function pathErrorText(
		code: ReturnType<typeof sourcePathErrorCode>,
		path: string | null
	): string {
		if (code === 'required') return i18n.t('sources.errors.pathRequired');
		if (code === 'control') return i18n.t('sources.errors.pathControl');
		if (code === 'absolute') return i18n.t('sources.errors.pathAbsolute', { path: path ?? '' });
		if (code === 'parent') return i18n.t('sources.errors.pathParent', { path: path ?? '' });
		return '';
	}

	function excludeErrorText(
		code: ReturnType<typeof sourcePathErrorCode>,
		pattern: string | null
	): string {
		if (code === 'control') return i18n.t('sources.errors.excludeControl');
		if (code === 'parent') {
			return i18n.t('sources.errors.excludeParent', { pattern: pattern ?? '' });
		}
		return '';
	}

	function addManualPath(): void {
		if (!editable) return;
		pathsTouched = true;
		const candidate = manualPath.trim();
		if (!candidate) return;
		const code = sourcePathErrorCode(candidate);
		if (code) {
			manualPathError = pathErrorText(code, candidate);
			return;
		}
		const canonical = canonicalTreePath(candidate);
		if (draft.paths.includes(canonical)) {
			manualPathError = i18n.t('sources.config.manual.duplicate');
			return;
		}
		draft.paths = selectTreePath(
			draft.paths,
			canonical,
			childrenByPath,
			treeSelectionOptions(rootPath, truncatedPaths)
		);
		manualPath = '';
		manualPathError = null;
	}

	function updateExcludes(value: string): void {
		if (!editable) return;
		excludesText = value;
		draft.excludes = parseExcludeLines(value);
	}

	function togglePreset(pattern: string): void {
		if (!editable) return;
		draft.excludes = addPresetExclude(draft.excludes, pattern);
		excludesText = excludesToText(draft.excludes);
	}

	async function locateInTree(path: string): Promise<void> {
		if (controlsDisabled || treeLoading || !canBrowseHost || !canLocatePath(path, missingPaths)) {
			return;
		}
		const canonical = canonicalTreePath(path);
		const targetAgentId = selectedAgentId;
		const targetRoot = canonicalTreePath(rootPath || '/') || '/';
		const { token } = treeGuard.next();
		treeLoading = false;
		treeLoadingPath = null;
		// Only request ancestors inside the active browse root; forbidden or
		// missing ancestors are skipped individually instead of aborting locate.
		const loaded = await loadTreeAncestorsWithinRoot(
			canonical,
			targetRoot,
			(ancestor) => browseHostTree(targetAgentId, ancestor),
			() =>
				treeGuard.isLatest(token) &&
				targetAgentId === selectedAgentId &&
				(canonicalTreePath(rootPath || '/') || '/') === targetRoot
		);
		if (
			loaded.cancelled ||
			!treeGuard.isLatest(token) ||
			targetAgentId !== selectedAgentId ||
			(canonicalTreePath(rootPath || '/') || '/') !== targetRoot
		) {
			return;
		}
		if (Object.keys(loaded.childrenByPath).length > 0) {
			const merged = { ...childrenByPath };
			for (const [ancestor, entries] of Object.entries(loaded.childrenByPath)) {
				merged[ancestor] = entries.map(mapEntry);
			}
			childrenByPath = merged;
		}
		expandedPaths = new Set([...expandedPaths, ...loaded.expandedPaths]);
		highlightedPath = canonical;
		await tick();
		if (!treeGuard.isLatest(token) || targetAgentId !== selectedAgentId) return;
		const escaped =
			typeof CSS !== 'undefined' && typeof CSS.escape === 'function'
				? CSS.escape(canonical)
				: canonical.replace(/"/g, '\\"');
		const row = document.querySelector(`[data-tree-row="${escaped}"]`);
		row?.scrollIntoView({ behavior: 'smooth', block: 'center' });
	}

	function collapseAll(): void {
		expandedPaths = new Set();
		highlightedPath = null;
	}

	function discardChanges(): void {
		const hostChanged = (draft.agent_id ?? '').trim() !== (initial.agent_id ?? '').trim();
		draft = cloneSourceDraft(initial);
		excludesText = excludesToText(draft.excludes);
		manualPath = '';
		manualPathError = null;
		localError = null;
		hostSwitchNotice = null;
		if (hostChanged) {
			navNotice = null;
			parentForbiddenPaths = new Set();
			rootForbidden = false;
			missingPaths = source && !source.agent_id ? [...(source.missing_paths ?? [])] : [];
			void loadRootTree();
		}
	}

	function requestCancel(): void {
		const target = mode === 'new' ? '/sources' : `/sources/${encodeURIComponent(sourceId)}`;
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

	async function copyYaml(): Promise<void> {
		if (yamlBlockReason !== null) return;
		if (await copyTextToClipboard(yamlText)) {
			toast.success(i18n.t('sources.toast.copiedYaml'));
		} else {
			toast.error(i18n.t('sources.toast.copyFailed'));
		}
	}

	async function save(): Promise<void> {
		saveAttempted = true;
		if (!canSave) return;
		saving = true;
		localError = null;
		const savedDraft = cloneSourceDraft(draft);
		try {
			const agentId = (savedDraft.agent_id ?? '').trim();
			if (mode === 'new') {
				const created = await api.createSource({
					name: savedDraft.name.trim(),
					paths: [...savedDraft.paths],
					excludes: [...savedDraft.excludes],
					...(agentId ? { agent_id: agentId } : {})
				});
				toast.success(i18n.t('sources.toast.created', { name: created.name }));
				allowLeave = true;
				await goto(`/sources/${encodeURIComponent(created.id)}`);
			} else {
				const updated = await api.updateSource(sourceId, {
					name: savedDraft.name.trim(),
					paths: [...savedDraft.paths],
					excludes: [...savedDraft.excludes],
					agent_id: agentId,
					managed_by: source?.managed_by ?? 'ui'
				});
				source = updated;
				missingPaths = updated.agent_id ? [] : [...(updated.missing_paths ?? missingPaths)];
				initial = savedDraft;
				hostSwitchNotice = null;
				toast.success(i18n.t('sources.toast.saved'));
			}
		} catch (caught) {
			localError = describeError(caught);
			toast.error(localError);
		} finally {
			saving = false;
		}
	}

	async function confirmDelete(): Promise<void> {
		if (!sourceId || usedBy.length > 0) return;
		deleting = true;
		deleteError = null;
		try {
			const name = source?.name ?? draft.name;
			await api.deleteSource(sourceId);
			deleteOpen = false;
			toast.success(i18n.t('sources.toast.deleted', { name }));
			allowLeave = true;
			await goto('/sources');
		} catch (caught) {
			const message = describeError(caught);
			const names = parseConflictBackupNames(message);
			if (names.length > 0) {
				let currentBackups: SourceBackupRef[] = [];
				try {
					currentBackups = await api.listBackups();
				} catch {
					currentBackups = [];
				}
				usedBy = resolveConflictBackupRefs(names, currentBackups, sourceId);
			}
			deleteError = message;
		} finally {
			deleting = false;
		}
	}

	function openDelete(): void {
		deleteError = null;
		deleteOpen = true;
	}
</script>

{#if loading}
	<div class="rounded-2xl border border-border bg-card p-10 text-center text-sm text-muted-foreground">
		{i18n.t('common.loading')}
	</div>
{:else if notFound}
	<div class="space-y-4">
		<Alert.Root variant="destructive">
			<Alert.Title>{i18n.t('sources.detail.notFoundTitle')}</Alert.Title>
			<Alert.Description>{i18n.t('sources.detail.notFoundDescription')}</Alert.Description>
		</Alert.Root>
		<Button variant="outline" href="/sources">{i18n.t('sources.detail.backToList')}</Button>
	</div>
{:else if gitopsOnly}
	<div class="space-y-6">
		<Breadcrumb.Root>
			<Breadcrumb.List>
				<Breadcrumb.Item>
					<Breadcrumb.Link href="/sources" class="text-xs">
						{i18n.t('sources.detail.breadcrumb')}
					</Breadcrumb.Link>
				</Breadcrumb.Item>
				<Breadcrumb.Separator />
				{#if mode === 'new'}
					<Breadcrumb.Item>
						<Breadcrumb.Page class="text-xs font-medium">
							{i18n.t('sources.new.breadcrumb')}
						</Breadcrumb.Page>
					</Breadcrumb.Item>
				{:else}
					<Breadcrumb.Item>
						<Breadcrumb.Link
							href={`/sources/${encodeURIComponent(sourceId)}`}
							class="text-xs"
						>
							{sourceId}
						</Breadcrumb.Link>
					</Breadcrumb.Item>
					<Breadcrumb.Separator />
					<Breadcrumb.Item>
						<Breadcrumb.Page class="text-xs font-medium">
							{i18n.t('sources.detail.config')}
						</Breadcrumb.Page>
					</Breadcrumb.Item>
				{/if}
			</Breadcrumb.List>
		</Breadcrumb.Root>

		<div class="flex flex-wrap items-center gap-2.5">
			<h1 class="text-2xl font-semibold tracking-tight">
				{mode === 'new' ? i18n.t('sources.new.title') : i18n.t('sources.detail.config')}
			</h1>
			<GitOpsOnlyBadge />
		</div>

		<GitOpsOnlyBanner
			variant="page"
			backHref={mode === 'config' ? `/sources/${encodeURIComponent(sourceId)}` : '/sources'}
			backLabel={mode === 'config'
				? i18n.t('gitopsOnly.backToDetail')
				: i18n.t('gitopsOnly.backToList')}
		/>
	</div>
{:else if loadError}
	<Alert.Root variant="destructive">
		<Alert.Title>{i18n.t('sources.editor.loadErrorTitle')}</Alert.Title>
		<Alert.Description>{loadError}</Alert.Description>
	</Alert.Root>
{:else}
	<div class="space-y-6">
		<Breadcrumb.Root>
			<Breadcrumb.List>
				<Breadcrumb.Item>
					<Breadcrumb.Link href="/sources" class="text-xs">
						{i18n.t('sources.detail.breadcrumb')}
					</Breadcrumb.Link>
				</Breadcrumb.Item>
				<Breadcrumb.Separator />
				{#if mode === 'new'}
					<Breadcrumb.Item>
						<Breadcrumb.Page class="text-xs font-medium">
							{i18n.t('sources.new.breadcrumb')}
						</Breadcrumb.Page>
					</Breadcrumb.Item>
				{:else}
					<Breadcrumb.Item>
						<Breadcrumb.Link
							href={`/sources/${encodeURIComponent(sourceId)}`}
							class="text-xs"
						>
							{source?.name ?? ''}
						</Breadcrumb.Link>
					</Breadcrumb.Item>
					<Breadcrumb.Separator />
					<Breadcrumb.Item>
						<Breadcrumb.Page class="text-xs font-medium">
							{i18n.t('sources.detail.config')}
						</Breadcrumb.Page>
					</Breadcrumb.Item>
				{/if}
			</Breadcrumb.List>
		</Breadcrumb.Root>

		<div class="flex flex-wrap items-center gap-2.5">
			<h1 class="text-2xl font-semibold tracking-tight">{title}</h1>
			{#if gitops && source}
				<Badge variant="secondary" title={gitManagedTitle(source.managed_by)}>
					<LockIcon class="size-3" aria-hidden="true" />
					{i18n.t('sources.badge.yaml')}
				</Badge>
			{/if}
		</div>

		{#if gitops}
			<div
				class="flex items-start gap-2.5 rounded-2xl border border-zinc-300 border-l-[3px] border-l-zinc-400 bg-zinc-100/80 px-5 py-3.5 text-xs text-zinc-700 dark:border-zinc-700 dark:border-l-zinc-500 dark:bg-zinc-900/60 dark:text-zinc-300"
			>
				<LockIcon class="mt-0.5 size-4 shrink-0 text-zinc-500" aria-hidden="true" />
				<span>{i18n.t('sources.config.gitopsBanner')}</span>
			</div>
		{/if}

		<div class="grid grid-cols-1 items-start gap-6 xl:grid-cols-[minmax(0,1fr)_390px]">
			<div class="min-w-0 space-y-5 pb-28">
				<!-- Basics -->
				<Card.Root>
					<Card.Header>
						<Card.Title class="text-sm">{i18n.t('sources.config.basics.title')}</Card.Title>
					</Card.Header>
					<Card.Content class="space-y-4">
						<div class="max-w-md space-y-1.5">
							<Label for="source-host">{i18n.t('sources.config.field.host')}</Label>
							<Select.Root
								type="single"
								value={selectedHostValue}
								onValueChange={handleHostChange}
								disabled={!editable || saving}
							>
								<Select.Trigger id="source-host" class="w-full text-xs">
									<span class="flex min-w-0 items-center gap-2 truncate">
										{#if selectedAgentId}
											<span
												class={cn(
													'size-2 shrink-0 rounded-full',
													hostAvailability === 'online'
														? 'bg-emerald-500'
														: hostAvailability === 'revoked'
															? 'bg-rose-500'
															: 'bg-zinc-400'
												)}
												aria-hidden="true"
											></span>
											<span class="truncate font-mono">
												{selectedAgentName || selectedAgentId}
											</span>
											{#if selectedAgent && !selectedAgent.revoked_at}
												<span class="shrink-0 text-[11px] text-muted-foreground">
													· {hostStatusLabel(selectedAgent)}
												</span>
											{/if}
										{:else}
											<ServerIcon class="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
											<span>{i18n.t('sources.config.field.hostLocal')}</span>
										{/if}
									</span>
								</Select.Trigger>
								<Select.Content>
									<Select.Item value={LOCAL_HOST_VALUE} label={i18n.t('sources.config.field.hostLocal')}>
										<span class="flex items-center gap-2 text-xs">
											<ServerIcon class="size-3.5 text-muted-foreground" aria-hidden="true" />
											<span>{i18n.t('sources.config.field.hostLocal')}</span>
										</span>
									</Select.Item>
									{#each hostOptions as agent (agent.id)}
										{@const kind = agentStatusKind(agent)}
										<Select.Item value={agent.id} label={agent.name}>
											<span class="flex w-full items-center justify-between gap-3 text-xs">
												<span class="flex min-w-0 items-center gap-2">
													<span
														class={cn(
															'size-2 shrink-0 rounded-full',
															kind === 'online' ? 'bg-emerald-500' : 'bg-zinc-400'
														)}
														aria-hidden="true"
													></span>
													<span class="truncate font-mono">{agent.name}</span>
												</span>
												<span class="shrink-0 text-[11px] text-muted-foreground">
													{hostStatusLabel(agent)}
												</span>
											</span>
										</Select.Item>
									{/each}
								</Select.Content>
							</Select.Root>
							<p class="px-1 text-[11px] text-muted-foreground">
								{i18n.t('sources.config.host.hint')}
							</p>
							{#if agentsLoadError && !selectedAgentId}
								<div class="flex flex-wrap items-center gap-2 px-1 text-[11px] text-amber-700 dark:text-amber-400" role="status">
									<span>{i18n.t('sources.config.host.agentsLoadError')}</span>
									<Button
										type="button"
										variant="outline"
										size="xs"
										disabled={agentsRetrying}
										onclick={() => void retryLoadAgents()}
									>
										<RotateCwIcon class="size-3" aria-hidden="true" />
										{i18n.t('sources.config.tree.retry')}
									</Button>
								</div>
							{/if}
						</div>

						{#if hostSwitchNotice}
							<div
								class="flex items-start justify-between gap-2 rounded-xl border border-sky-200 bg-sky-50/70 px-3.5 py-2.5 text-xs text-sky-900 dark:border-sky-900/60 dark:bg-sky-950/30 dark:text-sky-200"
								role="status"
							>
								<span>{hostSwitchNotice}</span>
								<button
									type="button"
									class="shrink-0 rounded-full p-0.5 text-sky-700 hover:bg-sky-100 dark:text-sky-300 dark:hover:bg-sky-900/50"
									aria-label={i18n.t('common.close')}
									onclick={() => (hostSwitchNotice = null)}
								>
									<XIcon class="size-3.5" aria-hidden="true" />
								</button>
							</div>
						{/if}

						<div class="max-w-md space-y-1.5">
							<Label for="source-name">
								{i18n.t('sources.config.field.name')}
								<span class="text-rose-500" aria-hidden="true">*</span>
							</Label>
							<Input
								id="source-name"
								bind:value={draft.name}
								placeholder={i18n.t('sources.config.field.namePlaceholder')}
								autocomplete="off"
								disabled={!editable || saving}
								class={cn(
									'font-mono text-xs',
									editable && validation.nameCode && 'border-rose-500'
								)}
							/>
							{#if editable}
								<div
									class={cn(
										'flex items-center gap-1 px-2 text-[11px]',
										validation.nameCode
											? 'text-rose-600 dark:text-rose-400'
											: 'text-emerald-600 dark:text-emerald-400'
									)}
								>
									{#if validation.nameCode}
										<AlertCircleIcon class="size-3.5 shrink-0" aria-hidden="true" />
										<span>
											{validation.nameCode === 'required'
												? i18n.t('sources.config.validation.nameRequired')
												: i18n.t('sources.config.validation.nameDuplicate', {
														name: draft.name.trim()
													})}
										</span>
									{:else}
										<CheckCircle2Icon class="size-3.5 shrink-0" aria-hidden="true" />
										<span>{i18n.t('sources.config.validation.nameAvailable')}</span>
									{/if}
								</div>
							{/if}
						</div>
					</Card.Content>
				</Card.Root>

				<!-- Paths picker -->
				<Card.Root class="overflow-hidden">
					<Card.Header class="flex flex-row items-center justify-between gap-3">
						<Card.Title class="text-sm">{i18n.t('sources.config.tree.title')}</Card.Title>
						{#if canBrowseHost}
							<Button
								type="button"
								variant="outline"
								size="xs"
								disabled={!editable || saving}
								onclick={collapseAll}
							>
								{i18n.t('sources.config.tree.collapseAll')}
							</Button>
						{/if}
					</Card.Header>
					<Card.Content class="space-y-3 p-0">
						<div class="space-y-1.5 border-b border-border bg-muted/30 px-5 py-3">
							<div class="flex items-center gap-2">
								<Input
									id="source-manual-path"
									bind:value={manualPath}
									aria-label={i18n.t('sources.config.manual.label')}
									placeholder={i18n.t('sources.config.manual.placeholder')}
									autocomplete="off"
									spellcheck={false}
									disabled={!editable || saving}
									class="font-mono text-xs"
									onkeydown={(event) => {
										if (event.key === 'Enter') {
											event.preventDefault();
											addManualPath();
										}
									}}
								/>
								<Button
									type="button"
									variant="outline"
									disabled={!editable || saving || !manualPath.trim()}
									onclick={addManualPath}
								>
									+ {i18n.t('sources.config.manual.add')}
								</Button>
							</div>
							{#if manualPathError}
								<p class="px-2 text-[11px] text-rose-600 dark:text-rose-400">{manualPathError}</p>
							{/if}
							{#if validation.pathsError && (mode === 'config' || pathsTouched || saveAttempted)}
								<p class="px-2 text-[11px] text-rose-600 dark:text-rose-400">
									{pathErrorText(validation.pathsErrorCode, validation.pathsErrorPath) ||
										validation.pathsError}
								</p>
							{/if}
						</div>

						{#if hostAvailability === 'offline'}
							<div class="px-5 pb-4" role="status">
								<div
									class="flex items-start gap-2.5 rounded-xl border border-amber-200 bg-amber-50/70 px-4 py-3 text-xs text-amber-900 dark:border-amber-900/60 dark:bg-amber-950/30 dark:text-amber-200"
								>
									<AlertCircleIcon class="mt-0.5 size-4 shrink-0 text-amber-600 dark:text-amber-400" aria-hidden="true" />
									<span>
										{i18n.t('sources.config.host.offlineBanner', {
											name: selectedAgentName || selectedAgentId
										})}
									</span>
								</div>
							</div>
						{:else if hostAvailability === 'revoked'}
							<div class="px-5 pb-4" role="alert">
								<Alert.Root variant="destructive">
									<Alert.Description>
										{i18n.t('sources.config.host.revokedBanner', {
											name: selectedAgentName || selectedAgentId
										})}
									</Alert.Description>
								</Alert.Root>
							</div>
						{:else if hostAvailability === 'unknown'}
							<div class="px-5 pb-4" role="status">
								<div
									class="flex flex-wrap items-center justify-between gap-2.5 rounded-xl border border-amber-200 bg-amber-50/70 px-4 py-3 text-xs text-amber-900 dark:border-amber-900/60 dark:bg-amber-950/30 dark:text-amber-200"
								>
									<span class="flex items-start gap-2.5">
										<AlertCircleIcon class="mt-0.5 size-4 shrink-0 text-amber-600 dark:text-amber-400" aria-hidden="true" />
										<span>
											{agentsLoadError
												? i18n.t('sources.config.host.agentsLoadErrorBanner')
												: i18n.t('sources.config.host.unknownBanner')}
										</span>
									</span>
									{#if agentsLoadError}
										<Button
											type="button"
											variant="outline"
											size="xs"
											disabled={agentsRetrying}
											onclick={() => void retryLoadAgents()}
										>
											<RotateCwIcon class="size-3" aria-hidden="true" />
											{i18n.t('sources.config.tree.retry')}
										</Button>
									{/if}
								</div>
							</div>
						{:else}
							<div class="flex flex-wrap items-center justify-between gap-2 border-b border-border px-4 py-2">
								<div class="flex min-w-0 items-center gap-1.5">
									<Button
										type="button"
										variant="outline"
										size="xs"
										disabled={!navState.canGoUp}
										aria-label={i18n.t('sources.config.tree.parentDir')}
										title={i18n.t('sources.config.tree.parentDir')}
										onclick={goParentDir}
									>
										<CornerLeftUpIcon class="size-3.5" aria-hidden="true" />
										<span class="font-mono">..</span>
									</Button>
									<Button
										type="button"
										variant="outline"
										size="xs"
										disabled={!navState.canGoRoot}
										aria-label={i18n.t('sources.config.tree.rootDir')}
										title={i18n.t('sources.config.tree.rootDir')}
										onclick={goRootDir}
									>
										<FolderRootIcon class="size-3.5" aria-hidden="true" />
										<span class="font-mono">/</span>
									</Button>
									<span
										class="ml-1 truncate font-mono text-xs text-muted-foreground"
										aria-label={i18n.t('sources.config.tree.currentPath')}
										data-testid="source-tree-current-path"
									>
										{navState.canonical}
									</span>
								</div>
							</div>

							{#if navNotice}
								<div class="px-4 pt-1" role="status">
									<div
										class="flex items-start gap-2 rounded-xl border border-amber-200 bg-amber-50/70 px-3.5 py-2 text-xs text-amber-900 dark:border-amber-900/60 dark:bg-amber-950/30 dark:text-amber-200"
									>
										<AlertCircleIcon class="mt-0.5 size-3.5 shrink-0 text-amber-600 dark:text-amber-400" aria-hidden="true" />
										<span>{navNotice}</span>
									</div>
								</div>
							{/if}

							{#if treeError}
								<div class="p-4">
									<Alert.Root variant="destructive">
										<Alert.Title>{i18n.t('sources.config.tree.errorTitle')}</Alert.Title>
										<Alert.Description class="flex flex-wrap items-center justify-between gap-3">
											<span>{treeError}</span>
											{#if treeErrorRetryable}
												<Button
													type="button"
													variant="outline"
													size="xs"
													onclick={retryTreeAction}
												>
													<RotateCwIcon class="size-3" aria-hidden="true" />
													{i18n.t('sources.config.tree.retry')}
												</Button>
											{/if}
										</Alert.Description>
									</Alert.Root>
								</div>
							{:else if treeLoading}
								<div class="space-y-2 p-4">
									{#each Array(4) as _, index (index)}
										<div class="h-4 w-2/3 animate-pulse rounded-full bg-muted"></div>
									{/each}
								</div>
							{:else}
								<div class="max-h-[440px] overflow-y-auto p-2">
									<SourceTree
										nodes={rootEntries}
										children={childrenByPath}
										expanded={expandedPaths}
										loadingPath={treeLoadingPath}
										selectedPaths={draft.paths}
										selectable={editable && !saving}
										{highlightedPath}
										onToggle={editable && !saving ? (entry) => void toggleDirectory(entry) : undefined}
										onSelect={handleSelect}
									/>
								</div>
							{/if}
							{#if truncatedPaths.size > 0}
								<p class="border-t border-border px-5 py-2 text-[11px] text-amber-700 dark:text-amber-400">
									{i18n.t('sources.config.tree.truncated')}
								</p>
							{/if}
						{/if}
					</Card.Content>
				</Card.Root>

				<!-- Exclude rules -->
				<Card.Root>
					<Card.Header>
						<Card.Title class="text-sm">{i18n.t('sources.config.excludes.title')}</Card.Title>
					</Card.Header>
					<Card.Content class="space-y-3">
						<div class="flex flex-wrap gap-1.5">
							{#each EXCLUDE_PRESETS as pattern (pattern)}
								{@const active = draft.excludes.includes(pattern)}
								<button
									type="button"
									disabled={!editable || saving}
									onclick={() => togglePreset(pattern)}
									class={cn(
										'rounded-full border px-3 py-1 font-mono text-[11px] transition-colors disabled:cursor-not-allowed disabled:opacity-60',
										active
											? 'border-primary bg-primary text-primary-foreground'
											: 'border-border bg-card text-muted-foreground hover:bg-muted'
									)}
								>
									+ {pattern}
								</button>
							{/each}
						</div>
						<div class="space-y-1.5">
							<Label for="source-excludes" class="text-xs">
								{i18n.t('sources.config.excludes.textareaLabel')}
							</Label>
							<Textarea
								id="source-excludes"
								value={excludesText}
								oninput={(event) => updateExcludes(event.currentTarget.value)}
								placeholder={'*.tmp\n.DS_Store\nnode_modules/'}
								rows={4}
								spellcheck={false}
								disabled={!editable || saving}
								class="min-h-24 max-h-[360px] resize-none overflow-y-auto rounded-2xl p-3.5 font-mono text-xs leading-relaxed"
							/>
						</div>
						{#if validation.excludesError}
							<p class="text-[11px] text-rose-600 dark:text-rose-400">
								{excludeErrorText(validation.excludesErrorCode, validation.excludesErrorPattern) ||
									validation.excludesError}
							</p>
						{/if}
						<p class="text-[11px] tabular-nums text-muted-foreground">
							{i18n.t('sources.config.excludes.meta', { n: draft.excludes.length })}
						</p>
					</Card.Content>
				</Card.Root>

				<!-- Danger Zone -->
				{#if mode === 'config' && !gitops}
					<div
						class="flex flex-col gap-4 rounded-2xl border border-rose-200 bg-rose-50/40 p-5 dark:border-rose-900/60 dark:bg-rose-950/20 sm:flex-row sm:items-center sm:justify-between"
					>
						<div class="space-y-1">
							<h2 class="text-sm font-semibold text-rose-700 dark:text-rose-400">
								{i18n.t('sources.config.danger.title')}
							</h2>
							<p class="text-xs text-rose-700/80 dark:text-rose-300/80">
								{usedBy.length > 0
									? i18n.t('sources.config.danger.used', { n: usedBy.length })
									: i18n.t('sources.config.danger.safe')}
							</p>
							{#if usedBy.length > 0}
								<div class="flex flex-wrap gap-1.5 pt-1">
									{#each usedBy as backup (backup.id || `unresolved:${backup.name}`)}
										{#if backup.id}
											<a
												href={`/backups/${encodeURIComponent(backup.id)}`}
												class="rounded-full border border-rose-200 bg-card px-2 py-0.5 text-[11px] text-rose-700 dark:border-rose-800 dark:text-rose-300"
											>
												{backup.name}
											</a>
										{:else}
											<span
												class="rounded-full border border-rose-200 bg-muted/50 px-2 py-0.5 text-[11px] text-rose-700 dark:border-rose-800 dark:text-rose-300"
												title={i18n.t('sources.config.danger.unresolved')}
											>
												{backup.name}
											</span>
										{/if}
									{/each}
								</div>
							{/if}
						</div>
						<Button
							type="button"
							variant="destructive"
							class="shrink-0 rounded-full bg-rose-600 text-white hover:bg-rose-700"
							disabled={usedBy.length > 0 || deleting}
							title={usedBy.length > 0
								? i18n.t('sources.config.danger.usedTip')
								: i18n.t('sources.config.danger.delete')}
							onclick={openDelete}
						>
							<Trash2Icon class="size-3.5" aria-hidden="true" />
							{i18n.t('sources.config.danger.delete')}
						</Button>
					</div>
				{/if}

				{#if localError}
					<Alert.Root variant="destructive">
						<Alert.Title>{i18n.t('sources.config.errorTitle')}</Alert.Title>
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
										{saving ? i18n.t('sources.config.action.saving') : i18n.t('sources.config.action.create')}
									</Button>
								{:else}
									<Button
										type="button"
										variant="outline"
										size="sm"
										disabled={saving}
										onclick={discardChanges}
									>
										{i18n.t('sources.config.action.discard')}
									</Button>
									<Button type="button" size="sm" disabled={!canSave} onclick={() => void save()}>
										{saving ? i18n.t('sources.config.action.saving') : i18n.t('sources.config.action.save')}
									</Button>
								{/if}
							</div>
						</div>
					</div>
				{/if}
			</div>

			<!-- Right sticky rail -->
			<div class="min-w-0 space-y-4 xl:sticky xl:top-16">
				<div class="overflow-hidden rounded-2xl border border-border bg-card shadow-xs">
					<div class="border-b border-border px-4 py-3 text-xs font-semibold tabular-nums">
						{i18n.t('sources.config.selected.title', { n: draft.paths.length })}
					</div>
					<div class="max-h-[260px] divide-y divide-border overflow-y-auto">
						{#if draft.paths.length === 0}
							<p class="p-4 text-xs leading-relaxed text-muted-foreground">
								{i18n.t('sources.config.selected.empty')}
							</p>
						{:else}
							{#each draft.paths as path (path)}
								{@const missing = isPathMissing(path, missingPaths)}
								<div class="flex items-start justify-between gap-2 px-4 py-2.5 text-xs">
									<div class="min-w-0 space-y-1">
										<button
											type="button"
											class={cn(
												'break-all text-left font-mono hover:underline disabled:cursor-not-allowed disabled:opacity-60',
												missing && 'text-muted-foreground'
											)}
											disabled={!editable || saving || treeLoading || missing}
											title={missing
												? i18n.t('sources.missing.tooltip')
												: i18n.t('sources.config.selected.locate')}
											onclick={() => void locateInTree(path)}
										>
											{path}
										</button>
										{#if missing}
											<div>
												<Tooltip.Root>
													<Tooltip.Trigger>
														{#snippet child({ props })}
															<span
																{...props}
																class="inline-flex rounded-full border border-amber-200 bg-amber-50 px-2 py-0.5 text-[10px] font-medium text-amber-700 dark:border-amber-800 dark:bg-amber-950/50 dark:text-amber-400"
															>
																{i18n.t('sources.missing.badge')}
															</span>
														{/snippet}
													</Tooltip.Trigger>
													<Tooltip.Content>{i18n.t('sources.missing.tooltip')}</Tooltip.Content>
												</Tooltip.Root>
											</div>
										{/if}
									</div>
									{#if editable}
										<button
											type="button"
											class="flex size-6 shrink-0 items-center justify-center rounded-full text-muted-foreground hover:bg-muted disabled:cursor-not-allowed disabled:opacity-50"
											disabled={saving}
											aria-label={i18n.t('sources.config.selected.remove', { path })}
											onclick={() => removePath(path)}
										>
											<XIcon class="size-3.5" aria-hidden="true" />
										</button>
									{/if}
								</div>
							{/each}
						{/if}
					</div>
				</div>

				<div class="overflow-hidden rounded-2xl border border-border bg-card shadow-xs">
					<div class="flex items-center justify-between gap-2 border-b border-border bg-muted/40 px-4 py-3">
						<span class="text-xs font-semibold">{i18n.t('sources.config.yaml.title')}</span>
						<Button
							type="button"
							size="sm"
							class="h-7 rounded-full px-3 text-[11px]"
							disabled={yamlBlockReason !== null}
							onclick={() => void copyYaml()}
						>
							<CopyIcon class="size-3" aria-hidden="true" />
							{i18n.t('sources.config.yaml.copy')}
						</Button>
					</div>
					{#if yamlBlockReason !== null}
						<div class="border-b border-amber-200 bg-amber-50/70 px-4 py-2.5 text-[11px] text-amber-900 dark:border-amber-900/60 dark:bg-amber-950/30 dark:text-amber-200" role="alert">
							<div class="flex flex-wrap items-center justify-between gap-2">
								<span>
									{yamlBlockReason === 'agents_unavailable'
										? i18n.t('sources.config.yaml.blockedAgentsError')
										: i18n.t('sources.config.yaml.blockedUnknownAgent')}
								</span>
								{#if yamlBlockReason === 'agents_unavailable'}
									<Button
										type="button"
										variant="outline"
										size="xs"
										disabled={agentsRetrying}
										onclick={() => void retryLoadAgents()}
									>
										<RotateCwIcon class="size-3" aria-hidden="true" />
										{i18n.t('sources.config.tree.retry')}
									</Button>
								{/if}
							</div>
						</div>
					{/if}
					<pre
						class="max-h-[300px] overflow-auto bg-muted/20 p-4 font-mono text-xs leading-relaxed"
						aria-readonly="true"
					><code class="block min-w-max">{#each yamlLines as line, lineIndex (lineIndex)}<div>{#each tokenizeYamlLine(line) as token, tokenIndex (tokenIndex)}<span class={yamlTokenClass(token.kind)}>{token.text}</span>{/each}</div>{/each}</code></pre>
				</div>
			</div>
		</div>
	</div>

	<DeleteSourceDialog
		bind:open={deleteOpen}
		sourceName={source?.name ?? ''}
		busy={deleting}
		error={deleteError}
		onConfirm={confirmDelete}
	/>

	<AlertDialog.Root bind:open={leaveDialogOpen}>
		<AlertDialog.Content class="sm:max-w-md">
			<AlertDialog.Header>
				<AlertDialog.Title>{i18n.t('sources.config.unsaved.title')}</AlertDialog.Title>
				<AlertDialog.Description>
					{i18n.t('sources.config.unsaved.description')}
				</AlertDialog.Description>
			</AlertDialog.Header>
			<AlertDialog.Footer>
				<AlertDialog.Cancel variant="outline" onclick={keepEditing}>
					{i18n.t('sources.config.unsaved.keepEditing')}
				</AlertDialog.Cancel>
				<Button
					type="button"
					variant="destructive"
					class="rounded-full bg-rose-600 text-white hover:bg-rose-700"
					onclick={discardAndLeave}
				>
					{i18n.t('sources.config.unsaved.discardLeave')}
				</Button>
			</AlertDialog.Footer>
		</AlertDialog.Content>
	</AlertDialog.Root>
{/if}
