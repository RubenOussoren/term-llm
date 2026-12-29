export interface ImageComment {
  id: string;
  x: number;
  y: number;
  text: string;
}

export function withComment(comments: ImageComment[], comment: ImageComment): ImageComment[] {
  const { id } = comment;
  const text = comment.text.trim();
  if (!text) return comments.filter((entry) => entry.id !== id);
  const saved = { ...comment, text };
  return comments.some((entry) => entry.id === id)
    ? comments.map((entry) => (entry.id === id ? saved : entry))
    : [...comments, saved];
}

export interface CommentedImage {
  number: number;
  comments: ImageComment[];
}

const percent = (value: number) => `${Number((value * 100).toFixed(1))}%`;

export function formatImageComments(images: CommentedImage[]): string {
  return images
    .map(({ number, comments }) => {
      const lines = comments.map(
        ({ x, y, text }, index) =>
          `${index + 1}. (x: ${percent(x)}, y: ${percent(y)}) ${text.trim().replace(/\n/g, '\n   ')}`,
      );
      return `Comments on image ${number}, positions from its top left:\n\n${lines.join('\n')}`;
    })
    .join('\n\n');
}
