import { mount, Text, View } from "nsh";
import { Action, Label, Modal, Row } from "./src/desktop/ui";
import { language } from "./src/desktop/i18n";

language.set("en");

function GlassModalPreview() {
  return (
    <View style={{ flex: 1, height: "100%", backgroundColor: "#0b1220" }}>
      <View
        style={{
          position: "absolute",
          left: 0,
          top: 0,
          right: 0,
          bottom: 0,
          backgroundImage:
            "linear-gradient(135deg, #0b1220 0%, #143a5a 24%, #d24b3f 42%, #f0b44b 58%, #1b7f6b 76%, #20162f 100%)",
        }}
      />
      <View
        style={{
          position: "absolute",
          left: 100,
          top: 110,
          width: 300,
          height: 300,
          borderRadius: 999,
          backgroundColor: "#ff5b4d",
          opacity: 0.76,
        }}
      />
      <View
        style={{
          position: "absolute",
          right: 90,
          top: 220,
          width: 320,
          height: 320,
          borderRadius: 999,
          backgroundColor: "#37d6c4",
          opacity: 0.7,
        }}
      />
      <View style={{ padding: 36, gap: 6 }}>
        <Text style={{ fontSize: 24, fontWeight: "600", letterSpacing: -0.5, color: "#ffffff" }}>Modal material probe</Text>
        <Text style={{ fontSize: 12.5, color: "#ffffffc4" }}>The shared dialog over a deliberately busy background.</Text>
      </View>
      <Modal
        testID="glass-modal"
        title="Keep running after closing"
        open
        width={560}
        onClose={() => {}}
        footer={() => (
          <Row justify="flex-end" gap={8}>
            <Action label="Cancel" onPress={() => {}} />
            <Action label="Continue" primary onPress={() => {}} />
          </Row>
        )}
      >
        <Label text="Closing the window keeps the kernel and proxy running. This dialog has a heading, supporting text, a footer and enough content to check contrast over moving, colorful material." />
        <Label text="A secondary line checks that muted text remains readable without becoming decoration." muted />
        <Label text="A third line verifies that the dialog remains usable with longer body copy and no special fixture styling." faint size={11.5} />
        <View style={{ height: 1, backgroundColor: "#0000001a", marginVertical: 4 }} />
        <Label text="The dialog should remain legible while the underlying content is deliberately busy." />
      </Modal>
    </View>
  );
}

mount(GlassModalPreview);
