import {AbsoluteFill, Audio, Composition, registerRoot, staticFile, useCurrentFrame} from 'remotion';

const Demo = ({title}) => {
	const frame = useCurrentFrame();
	return (
		<AbsoluteFill style={{backgroundColor: '#101820', color: 'white', fontFamily: 'sans-serif'}}>
			<Audio src={staticFile('tone.wav')} />
			{Array.from({length: 40}, (_, i) => (
				<div
					key={i}
					style={{
						position: 'absolute',
						left: 960 + Math.cos(frame / 40 + i) * (100 + i * 18),
						top: 500 + Math.sin(frame / 40 + i) * (60 + i * 10),
						width: 60,
						height: 60,
						borderRadius: 30,
						background: `hsl(${i * 9 + frame}, 80%, 60%)`,
						filter: 'blur(4px)',
					}}
				/>
			))}
			<h1 style={{position: 'absolute', left: 80, top: 40, fontSize: 90}}>
				{title} {frame}
			</h1>
		</AbsoluteFill>
	);
};

registerRoot(() => (
	<Composition id="Demo" component={Demo} width={1920} height={1080} fps={30} durationInFrames={600} defaultProps={{title: 'gpuddle'}} />
));
