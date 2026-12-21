import { mount, Text, View } from "nsh";

function Swatch(p: { label: string; style: any; caption: string }) {
  return (
    <View style={{ flex: 1, minWidth: 0, gap: 10 }}>
      <View
        style={{
          borderRadius: 18,
          borderWidth: 1,
          borderColor: "#ffffff66",
          paddingHorizontal: 20,
          paddingVertical: 18,
          gap: 8,
          boxShadow: [
            { x: 0, y: 18, blur: 42, color: "#0000004d" },
            { x: 0, y: 0, blur: 0, spread: 1, color: "#ffffff2e", inset: true },
          ],
          height: 250,
          ...p.style,
        }}
      >
        <Text style={{ fontSize: 19, fontWeight: "600", color: "#ffffff" }}>{p.label}</Text>
        <Text style={{ fontSize: 12.5, lineHeight: 18, color: "#ffffffd9" }}>{p.caption}</Text>
        <View style={{ height: 1, backgroundColor: "#ffffff3d", marginTop: 10, marginBottom: 6 }} />
        <Text style={{ fontSize: 12, lineHeight: 18, color: "#ffffffb8" }}>
          Floating surfaces should keep their content readable over moving, high-contrast material.
        </Text>
        <View style={{ marginTop: "auto", flexDirection: "row", alignItems: "center", gap: 8 }}>
          <View style={{ width: 8, height: 8, borderRadius: 999, backgroundColor: "#6fe7b7" }} />
          <Text style={{ fontSize: 11.5, fontWeight: "600", color: "#ffffff" }}>Readable control</Text>
        </View>
      </View>
    </View>
  );
}

function GlassProbe() {
  return (
    <View style={{ flex: 1, height: "100%", padding: 36, gap: 22, backgroundColor: "#0b1220" }}>
      {/* Deliberate high-frequency content makes blur and glass behavior obvious. */}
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
          left: 70,
          top: 100,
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
          right: 70,
          top: 180,
          width: 330,
          height: 330,
          borderRadius: 999,
          backgroundColor: "#37d6c4",
          opacity: 0.7,
        }}
      />
      <View style={{ gap: 5 }}>
        <Text style={{ fontSize: 24, fontWeight: "600", letterSpacing: -0.5, color: "#ffffff" }}>Material probe</Text>
        <Text style={{ fontSize: 12.5, color: "#ffffffc4" }}>
          Same geometry, same content: solid vs. blur vs. native Liquid Glass.
        </Text>
      </View>
      <View style={{ flexDirection: "row", gap: 16, flex: 1, minHeight: 0 }}>
        <Swatch
          label="Solid"
          caption="Opaque fallback used on Windows and systems without materials."
          style={{ backgroundColor: "#1b2436" }}
        />
        <Swatch
          label="Blur fallback"
          caption="backdropFilter only: macOS before 26 and non-glass surfaces."
          style={{ backgroundColor: "#ffffff1f", backdropFilter: "blur(22px)" }}
        />
        <Swatch
          label="Liquid Glass"
          caption="glassEffect regular with the same blur as fallback on older systems."
          style={{ backgroundColor: "#ffffff1f", glassEffect: "regular", backdropFilter: "blur(22px)" }}
        />
      </View>
    </View>
  );
}

mount(GlassProbe);
