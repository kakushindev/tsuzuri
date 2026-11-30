/** A Material Symbols Outlined icon. Decorative unless it has a label. */
export function Icon(props: { name: string; label?: string; filled?: boolean; size?: number; class?: string }) {
  return (
    <span
      class={"icon " + (props.class ?? "")}
      data-filled={props.filled ? "true" : undefined}
      style={props.size ? { "font-size": `${props.size}px` } : undefined}
      aria-hidden={props.label ? undefined : "true"}
      role={props.label ? "img" : undefined}
      aria-label={props.label}
    >{props.name}</span>
  );
}
