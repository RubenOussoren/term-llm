import type { Attachment } from './types';

export interface AttachmentPolicy {
  /** Only protocol version 1 enables binary uploads. */
  uploadRefs?: boolean;
  linkedUploads?: boolean;
  maxCount: number;
  maxBytes: number;
  mimeTypes: string[];
  extensions: string[];
}

export const DEFAULT_ATTACHMENT_POLICY: AttachmentPolicy = Object.freeze({
  maxCount: 10,
  maxBytes: 20 * 1024 * 1024,
  mimeTypes: ['*/*'],
  extensions: [],
});

export interface AttachmentValidationError {
  code: 'too_many' | 'empty' | 'too_large' | 'unsupported';
  message: string;
}

export function storedAttachment({
  file: _file,
  dataURL: _dataURL,
  previewURL: _previewURL,
  markup: _markup,
  ...attachment
}: Attachment): Attachment {
  return attachment;
}

export function attachmentExtension(name: string): string {
  const index = name.lastIndexOf('.');
  return index >= 0 ? name.slice(index).toLowerCase() : '';
}

export function attachmentTypeLabel(name: string): string {
  return /\.([a-z0-9]{1,8})$/i.exec(name)?.[1].toUpperCase() || 'File';
}

export function validateAttachmentFile(
  file: Pick<File, 'name' | 'type' | 'size'>,
  existingCount: number,
  policy: AttachmentPolicy,
): AttachmentValidationError | null {
  if (existingCount >= policy.maxCount)
    return {
      code: 'too_many',
      message: `${file.name}: the attachment limit is ${policy.maxCount} files.`,
    };
  if (file.size <= 0)
    return { code: 'empty', message: `${file.name}: empty files are not supported.` };
  if (file.size > policy.maxBytes)
    return {
      code: 'too_large',
      message: `${file.name}: ${(file.size / 1024 / 1024).toFixed(1)} MB exceeds the ${(policy.maxBytes / 1024 / 1024).toFixed(0)} MB limit.`,
    };
  const mime = file.type.toLowerCase();
  const extension = attachmentExtension(file.name);
  if (
    !policy.mimeTypes.includes('*/*') &&
    !policy.mimeTypes.includes(mime) &&
    !policy.extensions.includes(extension)
  )
    return {
      code: 'unsupported',
      message: `${file.name}: this file type is not supported.`,
    };
  return null;
}

export function attachmentAccept(policy: AttachmentPolicy): string {
  if (policy.mimeTypes.includes('*/*')) return '';
  return [...new Set([...policy.mimeTypes, ...policy.extensions])].join(',');
}

// Only these formats are prepared and sent as native model images.
export function isNativeImageType(type: string): boolean {
  return ['image/jpeg', 'image/png', 'image/gif', 'image/webp'].includes(type.toLowerCase());
}

/** Compact byte label for a chip (`1.2 KB`, `3.4 MB`); empty when unknown. */
export function formatAttachmentSize(bytes?: number): string {
  const value = Number(bytes);
  if (!Number.isFinite(value) || value <= 0) return '';
  if (value < 1024) return `${Math.round(value)} B`;
  const units = ['KB', 'MB', 'GB'];
  let scaled = value / 1024;
  let unit = 0;
  // The 1023.95 bound promotes before rounding, so 1,048,575 B reads 1 MB
  // rather than the nonsensical 1024 KB that toFixed(1) would produce.
  while (scaled >= 1023.95 && unit < units.length - 1) {
    scaled /= 1024;
    unit += 1;
  }
  const rounded = scaled.toFixed(1).replace(/\.0$/, '');
  return `${rounded} ${units[unit]}`;
}
