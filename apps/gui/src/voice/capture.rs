//! Microphone capture.
//!
//! Rune's `Recorder` writes a file on macOS and is unsupported on Windows, so
//! the app owns the input stream itself. cpal hands us the device's native
//! rate and channels; this module downmixes to mono, publishes a peak for the
//! meter, and resamples to the 16 kHz the speech engines take.
//!
//! The stream never leaves the worker thread. That is deliberate: cpal's
//! stream is not `Send` on every backend, and no UI frame should wait for an
//! audio driver.

use std::sync::atomic::{AtomicU32, Ordering};
use std::sync::{Arc, Mutex};

use cpal::traits::{DeviceTrait, HostTrait, StreamTrait};
use cpal::{SampleFormat, Stream, StreamConfig};
use rubato::{FftFixedIn, Resampler};

const TARGET_RATE: u32 = 16_000;
const RESAMPLE_CHUNK: usize = 1024;

pub struct Capture {
    stream: Option<Stream>,
    samples: Arc<Mutex<Vec<f32>>>,
    error: Arc<Mutex<Option<String>>>,
    level: Arc<AtomicU32>,
    sample_rate: u32,
}

impl Capture {
    /// Open the default input and start capturing.
    pub fn start(level: Arc<AtomicU32>) -> Result<Capture, String> {
        let host = cpal::default_host();
        let device = host
            .default_input_device()
            .ok_or_else(|| "マイクが見つかりません".to_owned())?;
        let supported = device
            .default_input_config()
            .map_err(|error| format!("マイクの構成を読めません: {error}"))?;
        let sample_rate = supported.sample_rate().0;
        let channels = supported.channels() as usize;
        let format = supported.sample_format();
        let config: StreamConfig = supported.config();
        let samples = Arc::new(Mutex::new(Vec::new()));
        let error: Arc<Mutex<Option<String>>> = Arc::new(Mutex::new(None));

        let stream = match format {
            SampleFormat::F32 => {
                let divisor = channels;
                build(
                    &device,
                    &config,
                    channels,
                    Arc::clone(&samples),
                    Arc::clone(&level),
                    Arc::clone(&error),
                    move |frame: &[f32]| frame.iter().copied().sum::<f32>() / divisor as f32,
                )?
            }
            SampleFormat::I16 => {
                let divisor = channels;
                build(
                    &device,
                    &config,
                    channels,
                    Arc::clone(&samples),
                    Arc::clone(&level),
                    Arc::clone(&error),
                    move |frame: &[i16]| {
                        frame
                            .iter()
                            .map(|value| *value as f32 / 32768.0)
                            .sum::<f32>()
                            / divisor as f32
                    },
                )?
            }
            SampleFormat::U16 => {
                let divisor = channels;
                build(
                    &device,
                    &config,
                    channels,
                    Arc::clone(&samples),
                    Arc::clone(&level),
                    Arc::clone(&error),
                    move |frame: &[u16]| {
                        frame
                            .iter()
                            .map(|value| (*value as f32 - 32768.0) / 32768.0)
                            .sum::<f32>()
                            / divisor as f32
                    },
                )?
            }
            SampleFormat::I8 => {
                let divisor = channels;
                build(
                    &device,
                    &config,
                    channels,
                    Arc::clone(&samples),
                    Arc::clone(&level),
                    Arc::clone(&error),
                    move |frame: &[i8]| {
                        frame.iter().map(|value| *value as f32 / 128.0).sum::<f32>()
                            / divisor as f32
                    },
                )?
            }
            SampleFormat::U8 => {
                let divisor = channels;
                build(
                    &device,
                    &config,
                    channels,
                    Arc::clone(&samples),
                    Arc::clone(&level),
                    Arc::clone(&error),
                    move |frame: &[u8]| {
                        frame
                            .iter()
                            .map(|value| (*value as f32 - 128.0) / 128.0)
                            .sum::<f32>()
                            / divisor as f32
                    },
                )?
            }
            SampleFormat::I32 => {
                let divisor = channels;
                build(
                    &device,
                    &config,
                    channels,
                    Arc::clone(&samples),
                    Arc::clone(&level),
                    Arc::clone(&error),
                    move |frame: &[i32]| {
                        frame
                            .iter()
                            .map(|value| *value as f32 / 2_147_483_648.0)
                            .sum::<f32>()
                            / divisor as f32
                    },
                )?
            }
            SampleFormat::U32 => {
                let divisor = channels;
                build(
                    &device,
                    &config,
                    channels,
                    Arc::clone(&samples),
                    Arc::clone(&level),
                    Arc::clone(&error),
                    move |frame: &[u32]| {
                        frame
                            .iter()
                            .map(|value| (*value as f64 - 2_147_483_648.0) / 2_147_483_648.0)
                            .sum::<f64>() as f32
                            / divisor as f32
                    },
                )?
            }
            SampleFormat::F64 => {
                let divisor = channels;
                build(
                    &device,
                    &config,
                    channels,
                    Arc::clone(&samples),
                    Arc::clone(&level),
                    Arc::clone(&error),
                    move |frame: &[f64]| (frame.iter().sum::<f64>() / divisor as f64) as f32,
                )?
            }
            other => return Err(format!("このマイクの形式には対応していません: {other:?}")),
        };
        stream
            .play()
            .map_err(|error| format!("マイクを開始できません: {error}"))?;
        Ok(Capture {
            stream: Some(stream),
            samples,
            error,
            level,
            sample_rate,
        })
    }

    /// Stop the device and return 16 kHz mono PCM.
    pub fn stop(mut self) -> Result<Vec<f32>, String> {
        // Dropping the stream stops the device callback before the buffer is
        // read, so no sample arrives after the take.
        self.stream.take();
        self.level.store(0.0f32.to_bits(), Ordering::Relaxed);
        if let Some(error) = self.error.lock().ok().and_then(|mut slot| slot.take()) {
            return Err(error);
        }
        let raw = self
            .samples
            .lock()
            .map(|mut samples| std::mem::take(&mut *samples))
            .unwrap_or_default();
        resample(&raw, self.sample_rate)
    }

    /// Stop without returning audio.
    pub fn cancel(mut self) {
        self.stream.take();
        self.level.store(0.0f32.to_bits(), Ordering::Relaxed);
    }
}

fn build<T>(
    device: &cpal::Device,
    config: &StreamConfig,
    channels: usize,
    samples: Arc<Mutex<Vec<f32>>>,
    level: Arc<AtomicU32>,
    error: Arc<Mutex<Option<String>>>,
    mono: impl Fn(&[T]) -> f32 + Send + 'static,
) -> Result<Stream, String>
where
    T: cpal::SizedSample,
{
    let channels = channels.max(1);
    device
        .build_input_stream(
            config,
            move |data: &[T], _| {
                if let Ok(mut target) = samples.lock() {
                    let mut peak = 0.0f32;
                    for frame in data.chunks(channels) {
                        let value = mono(frame);
                        peak = peak.max(value.abs());
                        target.push(value);
                    }
                    level.store(peak.to_bits(), Ordering::Relaxed);
                }
            },
            move |stream_error| {
                if let Ok(mut slot) = error.lock() {
                    *slot = Some(format!("マイクが停止しました: {stream_error}"));
                }
            },
            None,
        )
        .map_err(|error| format!("マイクを開けません: {error}"))
}

fn resample(input: &[f32], input_rate: u32) -> Result<Vec<f32>, String> {
    if input.is_empty() {
        return Err("録音が空でした".to_owned());
    }
    if input_rate == TARGET_RATE {
        return Ok(input.to_vec());
    }
    let mut resampler = FftFixedIn::<f32>::new(
        input_rate as usize,
        TARGET_RATE as usize,
        RESAMPLE_CHUNK,
        2,
        1,
    )
    .map_err(|error| format!("サンプルレートを変換できません: {error}"))?;
    let expected = (input.len() as f64 * TARGET_RATE as f64 / input_rate as f64).round() as usize;
    let mut output = Vec::with_capacity(expected + RESAMPLE_CHUNK);
    let mut position = 0;
    while position + RESAMPLE_CHUNK <= input.len() {
        let chunk = &input[position..position + RESAMPLE_CHUNK];
        let converted = resampler
            .process(&[chunk], None)
            .map_err(|error| format!("サンプルレートを変換できません: {error}"))?;
        if let Some(channel) = converted.first() {
            output.extend_from_slice(channel);
        }
        position += RESAMPLE_CHUNK;
    }
    if position < input.len() {
        // The FFT resampler holds back part of a chunk while it filters. Pad
        // the last chunk enough that the final real samples come out, then
        // truncate the padding away.
        let mut tail = input[position..].to_vec();
        tail.resize(RESAMPLE_CHUNK * 2, 0.0);
        for chunk in tail.chunks(RESAMPLE_CHUNK) {
            let converted = resampler
                .process(&[chunk], None)
                .map_err(|error| format!("サンプルレートを変換できません: {error}"))?;
            if let Some(channel) = converted.first() {
                output.extend_from_slice(channel);
            }
        }
    }
    output.truncate(expected.min(output.len()));
    if output.is_empty() {
        return Err("録音が空でした".to_owned());
    }
    Ok(output)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_device_rate_is_resampled_to_sixteen_kilohertz() {
        let input: Vec<f32> = (0..4_800)
            .map(|index| (index as f32 * 2.0 * std::f32::consts::PI * 440.0 / 48_000.0).sin())
            .collect();
        let output = resample(&input, 48_000).expect("resample");
        assert!((output.len() as i64 - 1_600).abs() <= 2, "{}", output.len());
        let energy: f32 = output.iter().map(|sample| sample * sample).sum();
        assert!(energy > 1.0, "the signal survived");
    }

    #[test]
    fn a_sixteen_kilohertz_input_is_left_alone() {
        let input = vec![0.25f32; 1_600];
        assert_eq!(resample(&input, 16_000).expect("identity"), input);
    }
}
