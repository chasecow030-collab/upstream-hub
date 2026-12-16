// Browser overload used by the recharge dialog.
declare module "qrcode" {
  export function toCanvas(
    canvas: HTMLCanvasElement,
    text: string,
    options?: { width?: number; margin?: number },
  ): Promise<HTMLCanvasElement>
}
