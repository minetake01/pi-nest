import { loadImage, type StoredImage } from "./hub";

/** An image that was attached or that a tool returned. */
export default function Thumbnail(props: { image: StoredImage }) {
  return <img class="thumbnail" alt={props.image.name || "画像"} title={props.image.name} ref={(element) => void loadImage(element, props.image)} />;
}
