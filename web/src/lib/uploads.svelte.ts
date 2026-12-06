// Resumable uploads from the browser, using the server's tus 1.0 endpoint
// (see /uploads in api/openapi.yaml). No dependency: the protocol is small.
import { ApiError, errorFromResponse } from './api';

const CHUNK = 8 * 1024 * 1024;
const PARALLEL = 2;
const MAX_RETRIES = 5;

export type UploadStatus = 'queued' | 'uploading' | 'done' | 'conflict' | 'error' | 'cancelled';

export class UploadTask {
	readonly id = crypto.randomUUID();
	sent = $state(0);
	status = $state<UploadStatus>('queued');
	error = $state<unknown>(null);
	/** Version of the existing file this upload replaces; 0 = new file. */
	baseVersion = 0;
	/** On conflict: the version of the file that's already there. */
	existingVersion = 0;
	url: string | null = null;
	xhr: XMLHttpRequest | null = null;
	/** The file made, once done. */
	nodeId = '';

	constructor(
		readonly file: File,
		readonly parentId: string
	) {}

	get name() {
		return this.file.name;
	}
	get size() {
		return this.file.size;
	}
}

const isCancelled = (t: UploadTask) => t.status === 'cancelled';
const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));
const tusHeaders = { 'Tus-Resumable': '1.0.0' };

/** tus metadata values are base64; names can be any Unicode, so encode UTF-8 first. */
function b64(s: string): string {
	let bin = '';
	for (const b of new TextEncoder().encode(s)) bin += String.fromCharCode(b);
	return btoa(bin);
}

async function create(t: UploadTask): Promise<boolean> {
	const meta = [
		['parent_id', t.parentId],
		['name', t.name],
		['base_version', String(t.baseVersion)],
		['mtime_ms', String(t.file.lastModified || Date.now())]
	]
		.map(([k, v]) => `${k} ${b64(v)}`)
		.join(',');
	let res: Response;
	try {
		res = await fetch('/api/v1/uploads', {
			method: 'POST',
			credentials: 'same-origin',
			headers: { ...tusHeaders, 'Upload-Length': String(t.size), 'Upload-Metadata': meta }
		});
	} catch {
		throw new ApiError(0, 'network');
	}
	if (res.status !== 201) throw await errorFromResponse(res);
	t.url = res.headers.get('Location');
	t.nodeId = res.headers.get('Kumokeep-Node-Id') ?? '';
	return t.nodeId !== ''; // an empty file is complete at once
}

async function head(t: UploadTask): Promise<number> {
	let res: Response;
	try {
		res = await fetch(t.url!, { method: 'HEAD', credentials: 'same-origin', headers: tusHeaders });
	} catch {
		throw new ApiError(0, 'network');
	}
	if (!res.ok) throw new ApiError(res.status, res.status === 404 ? 'not_found' : 'unknown');
	return Number(res.headers.get('Upload-Offset') ?? 0);
}

/** Sends one chunk starting at offset; resolves with the new offset. */
function patch(t: UploadTask, offset: number): Promise<number> {
	return new Promise((resolve, reject) => {
		const xhr = new XMLHttpRequest();
		t.xhr = xhr;
		xhr.open('PATCH', t.url!);
		xhr.setRequestHeader('Tus-Resumable', '1.0.0');
		xhr.setRequestHeader('Upload-Offset', String(offset));
		xhr.setRequestHeader('Content-Type', 'application/offset+octet-stream');
		xhr.upload.onprogress = (e) => (t.sent = offset + e.loaded);
		xhr.onload = async () => {
			if (xhr.status === 204) {
				t.nodeId = xhr.getResponseHeader('Kumokeep-Node-Id') ?? ''; // on the last chunk
				resolve(Number(xhr.getResponseHeader('Upload-Offset')));
			} else {
				reject(
					await errorFromResponse({
						status: xhr.status,
						json: async () => JSON.parse(xhr.responseText || '{}')
					})
				);
			}
		};
		xhr.onerror = () => reject(new ApiError(0, 'network'));
		xhr.onabort = () => reject(new ApiError(0, 'network'));
		xhr.send(t.file.slice(offset, offset + CHUNK));
	});
}

async function run(t: UploadTask): Promise<void> {
	t.status = 'uploading';
	t.error = null;
	try {
		if (!t.url) {
			t.sent = 0;
			if (await create(t)) {
				t.sent = t.size;
				t.status = 'done';
				return;
			}
		}
		let offset = t.sent > 0 ? await head(t) : 0;
		let retries = 0;
		while (offset < t.size) {
			try {
				offset = await patch(t, offset);
				t.sent = offset;
				retries = 0;
			} catch (err) {
				if (isCancelled(t)) return;
				if (err instanceof ApiError && err.code === 'network' && retries < MAX_RETRIES) {
					retries++;
					await sleep(500 * 2 ** retries);
					offset = await head(t); // resume from what the server has
					continue;
				}
				if (err instanceof ApiError && err.code === 'upload_offset_mismatch') {
					offset = await head(t);
					continue;
				}
				throw err;
			}
		}
		t.status = 'done';
	} catch (err) {
		if (isCancelled(t)) return;
		t.url = null; // the server discards a failed upload
		const current = err instanceof ApiError ? Number(err.params.current_version ?? 0) : 0;
		if (err instanceof ApiError && err.code === 'version_conflict' && current > 0) {
			t.existingVersion = current;
			t.status = 'conflict';
		} else {
			t.error = err;
			t.status = 'error';
		}
	} finally {
		t.xhr = null;
	}
}

/**
 * Files added together, with something to do with them once uploaded (add
 * them to an album). It gets them in the order they were added, each once:
 * a file still uploading holds back those after it; one that failed or
 * waits on a name conflict doesn't, and follows if it's done later.
 */
class Batch {
	private passed = new Set<UploadTask>();
	private chain: Promise<unknown> = Promise.resolve();

	constructor(
		readonly tasks: UploadTask[],
		private readonly then: (done: UploadTask[]) => Promise<unknown>
	) {}

	settle() {
		const ready: UploadTask[] = [];
		for (const t of this.tasks) {
			if (t.status === 'queued' || t.status === 'uploading') break;
			if (t.status === 'done' && t.nodeId && !this.passed.has(t)) {
				this.passed.add(t);
				ready.push(t);
			}
		}
		if (ready.length) this.chain = this.chain.then(() => this.then(ready)).catch(() => {});
	}
}

class Uploads {
	tasks = $state<UploadTask[]>([]);
	private batches: Batch[] = [];

	/** Queues files; then, if given, gets them once uploaded (see Batch). */
	add(files: Iterable<File>, parentId: string, then?: (done: UploadTask[]) => Promise<unknown>) {
		const added = [...files].map((f) => new UploadTask(f, parentId));
		this.tasks.push(...added);
		if (then) this.batches.push(new Batch(this.tasks.slice(-added.length), then));
		this.pump();
	}

	private pump() {
		let running = this.tasks.filter((t) => t.status === 'uploading').length;
		for (const t of this.tasks) {
			if (running >= PARALLEL) break;
			if (t.status !== 'queued') continue;
			running++;
			run(t).finally(() => {
				this.settle();
				this.pump();
			});
		}
	}

	private settle() {
		for (const b of this.batches) b.settle();
		// A batch with nothing left to wait for is finished.
		this.batches = this.batches.filter((b) => b.tasks.some((t) => t.status !== 'done' && t.status !== 'cancelled' && this.tasks.includes(t)));
	}

	/** Overwrite the existing file (after a conflict). */
	replace(t: UploadTask) {
		t.baseVersion = t.existingVersion;
		t.status = 'queued';
		this.pump();
	}

	retry(t: UploadTask) {
		t.status = 'queued';
		this.pump();
	}

	cancel(t: UploadTask) {
		t.status = 'cancelled';
		t.xhr?.abort();
		if (t.url) fetch(t.url, { method: 'DELETE', credentials: 'same-origin', headers: tusHeaders }).catch(() => {});
		t.url = null;
		this.settle();
	}

	dismiss(t: UploadTask) {
		this.tasks = this.tasks.filter((x) => x !== t);
		this.settle();
	}

	clearFinished() {
		this.tasks = this.tasks.filter((t) => t.status === 'queued' || t.status === 'uploading' || t.status === 'conflict' || t.status === 'error');
	}

	get active() {
		return this.tasks.some((t) => t.status === 'queued' || t.status === 'uploading');
	}
}

/** One queue for the whole app, so uploads continue while navigating. */
export const uploads = new Uploads();
