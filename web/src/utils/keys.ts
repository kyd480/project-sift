import type { KeyFormat, PayloadExtract } from '../api/types.ts';

export interface KeyTreeNode {
  id: string;
  label: string;
  fullPath: string;
  isExtracted: boolean;
  children: KeyTreeNode[];
}

/**
 * Splits a canonical dot-bracket path into display tokens while keeping
 * bracket-quoted segments like ["a.b"] and [] array suffixes intact.
 */
export function tokenizeKeyPath(path: string): string[] {
  const tokens: string[] = [];
  let i = 0;
  const n = path.length;

  while (i < n) {
    if (path[i] === '.') {
      i++;
      continue;
    }

    if (path[i] === '[') {
      const rest = path.slice(i);
      if (rest.startsWith('[]')) {
        const last = tokens.at(-1);
        if (last !== undefined) {
          tokens[tokens.length - 1] = `${last}[]`;
        } else {
          tokens.push('[]');
        }
        i += 2;
        continue;
      }

      if (rest.startsWith('["')) {
        let j = i + 2;
        let escaped = false;
        while (j < n) {
          const ch = path[j];
          if (escaped) {
            escaped = false;
          } else if (ch === '\\') {
            escaped = true;
          } else if (ch === '"' && path[j + 1] === ']') {
            j += 2;
            break;
          }
          j++;
        }
        tokens.push(path.slice(i, j));
        i = j;
        continue;
      }
    }

    let end = i;
    while (end < n && path[end] !== '.' && path[end] !== '[') {
      end++;
    }
    if (end > i) {
      tokens.push(path.slice(i, end));
      i = end;
    } else {
      tokens.push(path.slice(i, i + 1));
      i++;
    }
  }

  return tokens;
}

export function buildKeyTree(keys: readonly string[]): KeyTreeNode[] {
  const roots: KeyTreeNode[] = [];
  const rootMap = new Map<string, KeyTreeNode>();
  const childMaps = new WeakMap<KeyTreeNode, Map<string, KeyTreeNode>>();

  for (const key of keys) {
    const segments = tokenizeKeyPath(key);
    if (segments.length === 0) {
      continue;
    }

    let currentLevel = roots;
    let currentMap = rootMap;
    let prefix = '';

    for (let idx = 0; idx < segments.length; idx++) {
      const seg = segments[idx];
      if (seg === undefined) {
        continue;
      }
      if (prefix === '') {
        prefix = seg;
      } else if (seg.startsWith('[')) {
        prefix = `${prefix}${seg}`;
      } else {
        prefix = `${prefix}.${seg}`;
      }

      let node = currentMap.get(seg);
      if (!node) {
        node = {
          id: prefix,
          label: seg,
          fullPath: prefix,
          isExtracted: idx === segments.length - 1,
          children: [],
        };
        currentMap.set(seg, node);
        currentLevel.push(node);
        childMaps.set(node, new Map<string, KeyTreeNode>());
      } else if (idx === segments.length - 1) {
        node.isExtracted = true;
      }

      currentLevel = node.children;
      let nextMap = childMaps.get(node);
      if (!nextMap) {
        nextMap = new Map<string, KeyTreeNode>();
        childMaps.set(node, nextMap);
      }
      currentMap = nextMap;
    }
  }

  return roots;
}

export function buildKeysJsonExport(
  batchId: string,
  keyFormat: KeyFormat,
  scopeLabel: string,
  keys: readonly string[],
  extracts: readonly PayloadExtract[],
): string {
  return JSON.stringify(
    {
      batchId,
      scope: scopeLabel,
      keyFormat,
      keyCount: keys.length,
      keys,
      payloads: extracts.map((ex) => ({
        payloadIndex: ex.payloadIndex,
        filename: ex.filename ?? null,
        status: ex.status,
        keys: ex.keys,
        documents: ex.documents,
      })),
    },
    null,
    2,
  );
}

function escapeCsvCell(raw: string): string {
  if (/[",\r\n]/.test(raw)) {
    return `"${raw.replaceAll('"', '""')}"`;
  }
  return raw;
}

export function buildKeysCsvExport(
  keyFormat: KeyFormat,
  keys: readonly string[],
  extracts: readonly PayloadExtract[],
): string {
  const header = ['key', 'key_format', 'payload_indices'].join(',');
  const payloadIndexMap = new Map<string, number[]>();
  for (const ex of extracts) {
    for (const k of ex.keys) {
      const list = payloadIndexMap.get(k);
      if (list) {
        if (!list.includes(ex.payloadIndex)) {
          list.push(ex.payloadIndex);
        }
      } else {
        payloadIndexMap.set(k, [ex.payloadIndex]);
      }
    }
  }

  const lines = keys.map((k) => {
    const indices = payloadIndexMap.get(k) ?? [];
    return [escapeCsvCell(k), escapeCsvCell(keyFormat), escapeCsvCell(indices.join(';'))].join(',');
  });

  return [header, ...lines].join('\n');
}

export function triggerFileDownload(filename: string, content: string, mimeType: string): void {
  const blob = new Blob([content], { type: mimeType });
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement('a');
  anchor.href = url;
  anchor.download = filename;
  anchor.style.display = 'none';
  document.body.appendChild(anchor);
  anchor.click();
  document.body.removeChild(anchor);
  URL.revokeObjectURL(url);
}
