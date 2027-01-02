import type { Attachment } from "./Composer";
import { loadImage, type StoredImage } from "./hub";
import { enlarge } from "./ImageViewer";

/** An image that is or was attached, or that a tool returned. A press enlarges it. */
export default function Thumbnail(props: { image: StoredImage | Attachment }) {
  const fill = (element: HTMLImageElement) => {
    const { image } = props;
    if ("data" in image) element.src = `data:${image.mime_type};base64,${image.data}`;
    else void loadImage(element, image);
  };
  return (
    <button class="image-btn" title={props.image.name} onClick={(e) => enlarge(e.currentTarget)}>
      <img class="thumbnail" alt={props.image.name || "画像"} ref={fill} />
    </button>
  );
}
