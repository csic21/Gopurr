import { Text } from "nsh";
import { Tooltip } from "nsh/base";
import { colors } from "../theme";
import { elevation, material } from "../ui/foundation";

/** Shared tooltip bubble for an element's `tooltip` prop. */
export function TooltipBubble(p: { text: string }) {
  return (
    <Tooltip
      class="transition-opacity duration-100 ease-out"
      startingClass="opacity-0"
      endingClass="opacity-0"
      style={{
        maxWidth: 320,
        paddingHorizontal: 10,
        paddingVertical: 6,
        borderWidth: 1,
        borderColor: colors().border,
        borderRadius: 10,
        boxShadow: elevation("popover"),
        ...material("popover"),
      }}
    >
      <Text style={{ fontSize: 12, lineHeight: 17, color: colors().text }}>{p.text}</Text>
    </Tooltip>
  );
}
