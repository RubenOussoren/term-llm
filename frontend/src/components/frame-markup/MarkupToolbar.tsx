import type { ButtonHTMLAttributes, ComponentChildren, JSX, Ref } from 'preact';
import { useId } from 'preact/hooks';
import { Icon, type IconName } from '../Icon';
import { SHAPES, type Shape } from '../../domain/image-markup';

export const INKS = [
  { name: 'Red', color: '#ff5548' },
  { name: 'Yellow', color: '#ffd60a' },
  { name: 'Green', color: '#32d74b' },
  { name: 'Blue', color: '#4aa8ff' },
  { name: 'White', color: '#ffffff' },
] as const;

const SHAPE_ICONS: Record<Shape, IconName> = {
  arrow: 'arrow-up-right',
  rectangle: 'square',
  ellipse: 'circle',
  line: 'minus',
};

export type Tool = 'select' | 'pen' | 'text' | 'shape' | 'eraser';
export type Menu = 'colors' | 'shapes';

interface ToolButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  label: string;
  icon: IconName;
  ref?: Ref<HTMLButtonElement>;
}

export function ToolButton({ label, icon, title = label, ...rest }: ToolButtonProps) {
  return (
    <button type="button" class="frame-markup-tool" aria-label={label} title={title} {...rest}>
      <Icon name={icon} />
    </button>
  );
}

interface Props {
  tool: Tool;
  shape: Shape;
  inkIndex: number;
  menu: Menu | null;
  disabled: boolean;
  onTool: (tool: Tool) => void;
  onMenu: (menu: Menu | null) => void;
  onShape: (shape: Shape) => void;
  onInk: (index: number) => void;
  children: ComponentChildren;
}

export function MarkupToolbar({
  tool,
  shape,
  inkIndex,
  menu,
  disabled,
  onTool,
  onMenu,
  onShape,
  onInk,
  children,
}: Props): JSX.Element {
  const shapesId = useId();
  const colorsId = useId();
  const toggle = (next: Menu) => onMenu(menu === next ? null : next);
  const toolButton = (name: string, icon: IconName, value: Tool) => (
    <ToolButton
      label={name}
      icon={icon}
      aria-pressed={tool === value}
      disabled={disabled}
      onClick={() => onTool(value)}
    />
  );
  return (
    <div class="frame-markup-tools" role="group" aria-label="Markup tools">
      {toolButton('Select', 'pointer', 'select')}
      {toolButton('Pen', 'scribble', 'pen')}
      {toolButton('Text', 'type', 'text')}
      <div class="frame-markup-popup">
        <ToolButton
          label={`Shape: ${shape}`}
          icon={tool === 'shape' ? SHAPE_ICONS[shape] : 'shapes'}
          title="Shapes"
          aria-pressed={tool === 'shape'}
          aria-expanded={menu === 'shapes'}
          aria-controls={shapesId}
          disabled={disabled}
          onClick={() => {
            onTool('shape');
            toggle('shapes');
          }}
        />
        <div
          id={shapesId}
          class="frame-markup-menu"
          role="group"
          aria-label="Shapes"
          hidden={menu !== 'shapes'}
        >
          {SHAPES.map((choice) => (
            <ToolButton
              key={choice}
              label={`Draw ${choice}`}
              icon={SHAPE_ICONS[choice]}
              title={choice[0].toUpperCase() + choice.slice(1)}
              aria-pressed={shape === choice}
              onClick={() => onShape(choice)}
            />
          ))}
        </div>
      </div>
      <div class="frame-markup-popup">
        <button
          type="button"
          class="frame-markup-swatch"
          title="Choose ink colour"
          aria-label={`Ink colour: ${INKS[inkIndex].name}`}
          aria-expanded={menu === 'colors'}
          aria-controls={colorsId}
          disabled={disabled}
          onClick={() => toggle('colors')}
        />
        <div
          id={colorsId}
          class="frame-markup-menu"
          role="group"
          aria-label="Ink colours"
          hidden={menu !== 'colors'}
        >
          {INKS.map(({ name, color }, index) => (
            <button
              key={name}
              type="button"
              class="frame-markup-swatch"
              style={{ '--markup-ink': color }}
              aria-label={`${name} ink`}
              title={`${name} ink`}
              aria-pressed={inkIndex === index}
              onClick={() => onInk(index)}
            />
          ))}
        </div>
      </div>
      {toolButton('Eraser', 'eraser', 'eraser')}
      {children}
    </div>
  );
}
