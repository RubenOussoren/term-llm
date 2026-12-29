import { expect, it } from 'vitest';
import { formatImageComments } from './image-comments';

it('numbers comments per image and gives their positions as percentages', () => {
  const text = formatImageComments([
    {
      number: 1,
      comments: [
        { id: 'a', x: 0.3784, y: 0.528, text: ' Larger \nand bold ' },
        { id: 'b', x: 0, y: 1, text: 'Why?' },
      ],
    },
    { number: 3, comments: [{ id: 'c', x: 0.5, y: 0.5, text: 'Remove' }] },
  ]);
  expect(text).toBe(
    [
      'Comments on image 1, positions from its top left:',
      '',
      '1. (x: 37.8%, y: 52.8%) Larger ',
      '   and bold',
      '2. (x: 0%, y: 100%) Why?',
      '',
      'Comments on image 3, positions from its top left:',
      '',
      '1. (x: 50%, y: 50%) Remove',
    ].join('\n'),
  );
});
