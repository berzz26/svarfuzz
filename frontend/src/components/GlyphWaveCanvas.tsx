import { useEffect, useRef } from "react";

const GLYPHS = ["अ", "ગ", "த", "ಕ", "λ", "∑", "∫", "→", "O(n)", "μ", "Δ", "∇"];

/**
 * DPR-aware multi-script & mathematical glyph wave backdrop adapted from torana-design.
 * Automatically disables continuous animation when prefers-reduced-motion is enabled.
 */
export function GlyphWaveCanvas({ className = "" }: { className?: string }) {
  const canvasRef = useRef<HTMLCanvasElement>(null);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const ctx = canvas.getContext("2d");
    if (!ctx) return;

    const reducedMotion = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    let rafId = 0;
    let width = 0;
    let height = 0;

    const resize = () => {
      const rect = canvas.getBoundingClientRect();
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      width = rect.width;
      height = rect.height;
      canvas.width = Math.max(1, Math.floor(width * dpr));
      canvas.height = Math.max(1, Math.floor(height * dpr));
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    };

    const drawFrame = (timeMs: number) => {
      ctx.clearRect(0, 0, width, height);
      const t = timeMs * 0.00055;
      const colSpacing = 54;
      const rowSpacing = 44;
      const cols = Math.ceil(width / colSpacing) + 1;
      const rows = Math.ceil(height / rowSpacing) + 1;

      ctx.textAlign = "center";
      ctx.textBaseline = "middle";
      ctx.font = '500 13px "JetBrains Mono", monospace';

      for (let r = 0; r < rows; r++) {
        for (let c = 0; c < cols; c++) {
          const x = c * colSpacing;
          const y = r * rowSpacing;
          const nx = x / Math.max(width, 1) - 0.5;
          const ny = y / Math.max(height, 1) - 0.5;
          const dist = Math.sqrt(nx * nx * 2.1 + ny * ny * 3.0);
          const fade = Math.max(0, 1 - dist * 1.35);
          if (fade <= 0.02) continue;

          const wave = Math.sin(c * 0.55 + t * 2.1) * Math.cos(r * 0.65 - t * 1.6);
          const alpha = (0.04 + (wave * 0.5 + 0.5) * 0.14) * fade;
          const glyph = GLYPHS[(r * 7 + c * 3) % GLYPHS.length];
          ctx.fillStyle = (r + c) % 3 === 0 ? `rgba(233, 108, 47, ${alpha.toFixed(3)})` : `rgba(106, 136, 226, ${alpha.toFixed(3)})`;
          ctx.fillText(glyph, x, y + wave * 4);
        }
      }

      if (!reducedMotion) {
        rafId = window.requestAnimationFrame(drawFrame);
      }
    };

    resize();
    drawFrame(0);
    window.addEventListener("resize", resize);
    return () => {
      window.removeEventListener("resize", resize);
      if (rafId) window.cancelAnimationFrame(rafId);
    };
  }, []);

  return <canvas ref={canvasRef} aria-hidden="true" className={`pointer-events-none ${className}`} />;
}
