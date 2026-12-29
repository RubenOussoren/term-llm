export async function loadImageFile(
  url: string,
  name: string,
  maxBytes: number,
  signal: AbortSignal,
): Promise<File> {
  const response = await fetch(new URL(url, location.href), {
    mode: 'same-origin',
    credentials: 'same-origin',
    signal,
  });
  const type = response.headers.get('Content-Type')?.split(';')[0].trim().toLowerCase() ?? '';
  if (!response.ok || !type.startsWith('image/')) throw new Error('Could not read this image.');
  if (Number(response.headers.get('Content-Length')) > maxBytes) {
    void response.body?.cancel();
    throw new Error('This image is too large to attach.');
  }
  const blob = await response.blob();
  const extension = type.slice(6).replace('jpeg', 'jpg').replace('svg+xml', 'svg');
  return new File(
    [blob],
    /\.[a-z0-9]{2,5}$/i.test(name) ? name : `${name || 'image'}.${extension}`,
    {
      type,
    },
  );
}
